"""Two Go Runtime processes, separate Git projects and real Jcode with loopback models."""

import http.server
import json
import os
import sys
import tempfile
import threading
import time
from pathlib import Path

from route_fixture import command, endpoints, env_for, service
from test_model_chain import Upstream, VERIFY, WORK


def exercise(binary, nodes, quota, *, lost=False, budget=None):
    with (tempfile.TemporaryDirectory(prefix='swarm-channel-') as tmp,
          http.server.ThreadingHTTPServer(('127.0.0.1', 0), Upstream) as server):
        root = Path(tmp).resolve()
        server.barrier = threading.Barrier(2)
        server.records = []
        server.rejected = False
        server.fault = 'worker_quota' if quota else None
        server.quota_sent = threading.Event()
        hub = root / 'hub.git'
        common = dict(GIT_AUTHOR_DATE='2020-01-01T00:00:00Z', GIT_COMMITTER_DATE='2020-01-01T00:00:00Z')
        command(['git', 'init', '--bare', '-q', str(hub)], env_for(root), root)
        peers = {}
        for name in sorted(set(nodes) | {'local'}):
            base = root / name
            repo = base / 'demo'
            repo.mkdir(parents=True)
            env = env_for(base) | common
            peers[name] = env
            command(['git', 'init', '-q'], env, repo)
            command(['git', 'remote', 'add', 'origin', 'https://example.invalid/demo'], env, repo)
            command(['git', 'remote', 'add', 'hub', str(hub)], env, repo)
            (repo / 'verify.py').write_text(VERIFY)
            command(['git', 'add', 'verify.py'], env, repo)
            command(['git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid', 'commit', '-qm', 'base'], env, repo)
            command([binary, 'init', '--project', repo], env, base)
            file = base / 'state/config.json'
            cfg = json.loads(file.read_text())
            if budget is not None and name == 'local':
                cfg['max_inference_requests'] = budget
            cfg.update(roots=[], workspace='git', worktrees=str(base / 'trees'), jcode_tools='write', timeout_seconds=45,
                       providers=endpoints(f'http://127.0.0.1:{server.server_port}/v1'))
            if name == 'local':
                cfg.update(checks={'verify': [sys.executable, '-B', 'verify.py']}, require_checks=True,
                           nodes={n: dict(host=n, binary='/test/swarmctl', projects=['demo'], slots=1,
                                          candidate_fetch_remote={'demo': 'hub'}) for n in nodes if n != 'local'})
            else:
                cfg['candidate_push_remote'] = {'demo': 'hub'}
            file.write_text(json.dumps(cfg))
        local = peers.pop('local')
        local['PATH'] = str(root) + os.pathsep + local['PATH']
        shim = root / 'ssh'
        shim.write_text(f'''#!{sys.executable}
import os, subprocess, sys
host, target, op = sys.argv[-3:]
assert target == '/test/swarmctl' and op in ('node-probe','node-exec','node-receipt','node-worker')
exe = {str(binary)!r}
env = {peers!r}[host]
if {lost!r} and host == 'peer' and op == 'node-worker':
    with subprocess.Popen([exe, op], env=env, stdout=subprocess.PIPE) as child:
        for line in child.stdout:
            if line.startswith(b'{{'):
                assert child.wait(timeout=5) == 0
                raise SystemExit(255)
            sys.stdout.buffer.write(line)
            sys.stdout.buffer.flush()
os.execve(exe, [exe, op], env)
''')
        shim.chmod(0o700)
        tasks = [dict(id=name, goal=name + '-task', action='jcode', node=node, write=[name + '.py'])
                 for name, node in zip(WORK, nodes, strict=True)]
        plan = dict(project='demo', goal='worker channel', mode='hybrid' if 'local' in nodes else 'remote',
                    commander='manual', tasks=tasks, checks=['verify'])

        def ctl(*args, data=None):
            return json.loads(command([binary, *args], local, root, raw=data))

        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with service([binary, 'serve'], local, root, local['SWARM_ADDR']):
                rid = ctl('submit', '-', '--key', 'channel', data=json.dumps(plan))['id']
                deadline = time.monotonic() + 65
                while time.monotonic() < deadline:
                    run = ctl('inspect', rid)
                    if run['state'] in ('blocked', 'awaiting_review') and all(a['status'] != 'running' for a in run['attempts']):
                        break
                    time.sleep(.2)
                else:
                    raise TimeoutError('workers did not settle')
                if not lost and any(a['status'] == 'unknown' for a in run['attempts']):
                    for a in run['attempts']:
                        error = a.get('error', '')
                        receipt = root / a['node'] / 'state/node-jobs' / a['id'] / 'receipt.json'
                        print('unexpected outcome', a['node'], a['status'], a.get('started'), a.get('ended'),
                              [s for s in ['deadline', 'grant', 'quota', 'exit status', 'signal', 'canceled', 'unknown', 'EOF'] if s in error],
                              'receipt:', receipt.is_file(), flush=True)
                if lost:
                    assert run['state'] == 'blocked'
                    unknown, = [a for a in run['attempts'] if a['status'] == 'unknown']
                    assert unknown['node'] == 'peer'
                    assert ctl('submit', '-', '--key', 'channel', data=json.dumps(plan))['id'] == rid
                    command([binary, 'recover', rid, unknown['id']], local, root)
                    run = ctl('inspect', rid)
                    assert any(a['id'] == unknown['id'] and a['status'] == 'failed' for a in run['attempts'])
                calls = sorted((r['task'], r['done']) for r in server.records)
                workers = [a for a in run['attempts'] if a['kind'] == 'worker']
                print(json.dumps(dict(nodes=nodes, quota=quota, lost=lost, budget=budget, run=rid, state=run['state'], calls=calls,
                                      workers=[(a['node'], a['status']) for a in workers], failure=run.get('model_failure'))), flush=True)
                assert sorted(a['node'] for a in workers) == sorted(nodes)
                assert run['inference_requests'] == len(calls)
                if budget == 2:
                    assert calls == [('intervals', False), ('serialize', False)]
                    assert run['state'] == 'blocked' and not run.get('model_failure')
                    assert all(a['status'] == 'failed' and a['error'] == 'model request budget exhausted' for a in workers)
                elif quota:
                    assert calls == [('intervals', False), ('serialize', False)]
                    assert run['state'] == 'blocked' and run['model_failure'] == 'quota_exhausted'
                    assert len(run['attempts']) == 2 and all(a['status'] == 'failed' for a in workers)
                    assert next(a['task'] for a in workers if a['id'] == run['blocking_attempt']) == 'intervals'
                    assert not run.get('delivery')
                else:
                    assert calls == sorted((name, done) for name in WORK for done in (True, False))
                    assert run['state'] == 'awaiting_review' and len(run['attempts']) == 3
                    assert all((Path(run['delivery']) / (name + '.py')).read_text() == text for name, text in WORK.items())
            with service([binary, 'serve'], local, root, local['SWARM_ADDR']):
                assert ctl('submit', '-', '--key', 'channel', data=json.dumps(plan))['id'] == rid
                restored = ctl('inspect', rid)
                assert all(restored.get(k) == run.get(k) for k in ['state','attempts','model_failure','blocking_attempt','inference_requests'])
                assert len(ctl('list')) == 1 and len(server.records) == len(calls)
            for name, env in dict(peers, local=local).items():
                assert not command(['git', 'status', '--porcelain'], env, root / name / 'demo')
        finally:
            server.shutdown()


if __name__ == '__main__':
    if not __debug__:
        raise SystemExit('assertions required')
    binary = Path(sys.argv[1]).resolve(strict=True)
    for nodes in [('local', 'peer'), ('peer', 'local'), ('peer', 'second')]:
        exercise(binary, nodes, True)
    exercise(binary, ('peer', 'second'), True, lost=True)
    exercise(binary, ('peer', 'second'), False, budget=2)
    exercise(binary, ('peer', 'second'), False)
