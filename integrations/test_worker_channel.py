"""Two Go Runtime processes, separate Git projects and real Jcode with loopback models."""

import contextlib
import http.server
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

from route_fixture import KEYS, command, endpoints, env_for, service
from test_model_chain import Upstream, VERIFY, WORK


def exercise(binary, nodes, quota, *, lost=False, budget=None, drop_signal=False, direct=False, lookup='offline', git_fault=None):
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
            if name != 'local' and not direct:
                for key in KEYS:
                    env.pop(key)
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
            cfg.update(roots=[], workspace='git', worktrees=str(base / 'trees'), jcode_tools='write', timeout_seconds=45)
            if name == 'local' or direct:
                cfg['providers'] = endpoints(f'http://127.0.0.1:{server.server_port}/v1')
            else:
                assert not any(cfg['providers'].values())
            if name == 'local':
                cfg.update(checks={'verify': [sys.executable, '-B', 'verify.py']}, require_checks=True,
                           nodes={n: dict(host=n, binary='/test/swarmctl', projects=['demo'], slots=1,
                                          candidate_fetch_remote={'demo': 'hub'}) for n in nodes if n != 'local'})
                if direct:
                    for node in cfg['nodes'].values():
                        node['model_access'] = 'direct'
            else:
                cfg['candidate_push_remote'] = {'demo': 'hub'}
            file.write_text(json.dumps(cfg))
        local = peers.pop('local')
        git_blocked = git_fault in ('changed-ref', 'unavailable')
        if git_fault:
            git = root / 'git'
            git.write_text(f'''#!{sys.executable}
import os, sys
from pathlib import Path
target = {shutil.which('git', path=local['PATH'])!r}
if {'fetch' if git_fault == 'fetch' else 'ls-remote'!r} in sys.argv and sys.argv[-1].startswith('refs/swarm/candidates/'):
    log = Path(__file__).parent/'reads'
    index = len(log.read_text().splitlines()) if log.exists() else 0
    with log.open('a') as stream:
        print(sys.argv[-1], file=stream)
    if index == {1 if git_fault in ('post-fetch', 'changed-ref', 'unavailable') else 0} or ({git_fault!r} == 'unavailable' and index > 1):
        if {git_fault!r} == 'changed-ref':
            print('f'*40 + '\\t' + sys.argv[-1])
            raise SystemExit(0)
        raise SystemExit(128)
os.execv(target, [target, *sys.argv[1:]])
''')
            git.chmod(0o700)
        local['PATH'] = str(root) + os.pathsep + local['PATH']
        shim = root / 'ssh'
        shim.write_text(f'''#!{sys.executable}
import json, os, subprocess, sys
from pathlib import Path
host, target, op = sys.argv[-3:]
assert target == '/test/swarmctl' and op in ('node-probe','node-exec','node-receipt','node-worker')
exe = {str(binary)!r}
env = {peers!r}[host]
base = Path(__file__).parent
if host == 'peer' and op in ('node-worker', 'node-receipt'):
    with (base/'operations').open('a') as log:
        print(op, file=log)
if op == 'node-receipt' and {lost!r} and host == 'peer' and not (base/'manual').exists():
    if {lookup!r} == 'offline':
        raise SystemExit(255)
    if {lookup!r} in ('tampered', 'conflict'):
        receipt = json.loads(subprocess.check_output([exe, op], env=env, input=sys.stdin.buffer.read()))
        if {lookup!r} == 'conflict':
            receipt['Result']['text'] = 'conflicting result'
        else:
            receipt['Result']['routes'][-1]['verification'] = 'reported'
        print(json.dumps(receipt))
        raise SystemExit(0)
if {lost!r} and host == 'peer' and op == 'node-worker':
    with subprocess.Popen([exe, op], env=env, stdout=subprocess.PIPE) as child:
        for line in child.stdout:
            if {drop_signal!r} and line.startswith(b'quota '):
                continue
            if line.startswith(b'{{'):
                assert child.wait(timeout=5) == 0
                (base/'lost-id').write_text(json.loads(line)['ID'])
                if {lookup!r} in ('lost_exit', 'conflict', 'oversized'):
                    sys.stdout.buffer.write(line)
                    if {lookup!r} == 'oversized':
                        sys.stdout.buffer.write(b'x' * (24 << 20))
                    sys.stdout.buffer.flush()
                raise SystemExit(255)
            sys.stdout.buffer.write(line)
            sys.stdout.buffer.flush()
    raise SystemExit(255)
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
            with contextlib.ExitStack() as coordinator:
                coordinator.enter_context(service([binary, 'serve'], local, root, local['SWARM_ADDR']))
                rid = ctl('submit', '-', '--key', 'channel', data=json.dumps(plan))['id']
                deadline = time.monotonic() + 65
                while time.monotonic() < deadline:
                    run = ctl('inspect', rid)
                    if run['state'] in ('blocked', 'awaiting_review') and all(a['status'] != 'running' for a in run['attempts']):
                        break
                    time.sleep(.2)
                else:
                    raise TimeoutError('workers did not settle')
                if not lost and not git_blocked and any(a['status'] == 'unknown' for a in run['attempts']):
                    for a in run['attempts']:
                        error = a.get('error', '')
                        receipt = root / a['node'] / 'state/node-jobs' / a['id'] / 'receipt.json'
                        print('unexpected outcome', a['node'], a['status'], a.get('started'), a.get('ended'),
                              [s for s in ['deadline', 'grant', 'quota', 'exit status', 'signal', 'canceled', 'unknown', 'EOF'] if s in error],
                              'receipt:', receipt.is_file(), flush=True)
                if lost:
                    operations = (root/'operations').read_text().splitlines()
                    assert operations == (['node-worker'] if quota or direct or lookup == 'oversized' else ['node-worker', 'node-receipt']), operations
                    if lookup in ('available', 'lost_exit'):
                        assert run['state'] == 'awaiting_review'
                        recovered, = [a for a in run['attempts'] if a['node'] == 'peer']
                        assert recovered['id'] == (root/'lost-id').read_text() and recovered['status'] == 'done'
                if lost and lookup not in ('available', 'lost_exit'):
                    (root/'manual').touch()
                    coordinator.close()
                    coordinator.enter_context(service([binary, 'serve'], local, root, local['SWARM_ADDR']))
                    assert run['state'] == 'blocked'
                    unknown, = [a for a in run['attempts'] if a['status'] == 'unknown']
                    assert unknown['node'] == 'peer' and not run.get('delivery')
                    assert len(run['attempts']) == 2
                    assert not (root/'local/state/runs'/rid/unknown['id']/'candidate.patch').exists()
                    if not quota:
                        assert run['inference_requests'] == len(server.records) == 4
                    assert ctl('submit', '-', '--key', 'channel', data=json.dumps(plan))['id'] == rid
                    receipt = root / 'peer/state/node-jobs' / unknown['id'] / 'receipt.json'
                    original = receipt.read_bytes()
                    altered = json.loads(original)
                    routes = altered['Result']['routes']
                    if drop_signal:
                        routes.clear()
                    elif quota:
                        routes[-1]['failure'] = 'rate_limited'
                    else:
                        assert len(routes) == 2
                        routes[-1]['verification'] = 'reported'
                    receipt.write_text(json.dumps(altered))
                    refused = subprocess.run([binary, 'recover', rid, unknown['id']], env=local, cwd=root,
                                             timeout=15, capture_output=True)
                    assert refused.returncode != 0, 'recovery accepted inconsistent worker grants'
                    assert ctl('inspect', rid)['attempts'] == run['attempts']
                    receipt.write_bytes(original)
                    command([binary, 'recover', rid, unknown['id']], local, root)
                    run = ctl('inspect', rid) if quota else ctl('wait', rid, '30')
                    expected = 'failed' if quota else 'done'
                    assert any(a['id'] == unknown['id'] and a['status'] == expected for a in run['attempts'])
                calls = sorted((r['task'], r['done']) for r in server.records)
                workers = [a for a in run['attempts'] if a['kind'] == 'worker']
                if git_fault:
                    peer, = [a for a in workers if a['node'] == 'peer']
                    assert (root/'operations').read_text().splitlines() == ['node-worker']
                    if git_blocked:
                        assert run['state'] == 'blocked' and peer['status'] == 'unknown' and not run.get('delivery')
                        assert len(run['attempts']) == 2 and len(calls) == 4
                    else:
                        assert run['state'] == 'awaiting_review' and peer['status'] == 'done', peer.get('error')
                    reads = 3 if git_fault in ('ls-remote', 'post-fetch', 'unavailable') else 2
                    assert (root/'reads').read_text().splitlines() == ['refs/swarm/candidates/'+peer['id']] * reads
                print(json.dumps(dict(nodes=nodes, quota=quota, lost=lost, lookup=lookup if lost else None, git_fault=git_fault, drop_signal=drop_signal, budget=budget, run=rid, state=run['state'], calls=calls,
                                      workers=[(a['node'], a['status']) for a in workers], failure=run.get('model_failure'))), flush=True)
                assert sorted(a['node'] for a in workers) == sorted(nodes)
                assert run['inference_requests'] == len(calls)
                if git_blocked:
                    assert not (root/'local/state/runs'/rid/peer['id']/'candidate.patch').exists()
                elif budget == 2:
                    assert calls == [('intervals', False), ('serialize', False)]
                    assert run['state'] == 'blocked' and not run.get('model_failure')
                    assert all(a['status'] == 'failed' and a['error'] == 'model request budget exhausted' for a in workers)
                elif quota:
                    expected_calls = [('intervals', False), ('serialize', False)]
                    if drop_signal and direct:
                        expected_calls.append(('serialize', True))
                    assert calls == expected_calls
                    assert run['state'] == 'blocked' and run['model_failure'] == 'quota_exhausted'
                    assert len(run['attempts']) == 2 and all(
                        a['status'] == ('done' if direct and drop_signal and a['task'] == 'serialize' else 'failed') for a in workers)
                    assert next(a['task'] for a in workers if a['id'] == run['blocking_attempt']) == 'intervals'
                    assert not run.get('delivery')
                else:
                    assert calls == sorted((name, done) for name in WORK for done in (True, False))
                    assert run['state'] == 'awaiting_review' and len(run['attempts']) == 3
                    assert all((Path(run['delivery']) / (name + '.py')).read_text() == text for name, text in WORK.items())
                    refs = command(['git', 'for-each-ref', '--format=%(objectname) %(refname)'], local, hub)
                    assert sorted(refs.splitlines()) == sorted(
                        a['result']['commit'] + ' refs/swarm/candidates/' + a['id'] for a in workers if a['node'] != 'local')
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
    exercise(binary, ('peer', 'local'), True, lost=True, drop_signal=True)
    exercise(binary, ('peer', 'local'), True, lost=True, drop_signal=True, direct=True)
    exercise(binary, ('local', 'peer'), False, direct=True)
    exercise(binary, ('local', 'peer'), False, lost=True)
    exercise(binary, ('local', 'peer'), False, lost=True, direct=True)
    for lookup in ['available', 'lost_exit', 'tampered', 'conflict', 'oversized']:
        exercise(binary, ('local', 'peer'), False, lost=True, lookup=lookup)
    for fault in ['ls-remote', 'fetch', 'post-fetch', 'changed-ref', 'unavailable']:
        exercise(binary, ('local', 'peer'), False, git_fault=fault)
    exercise(binary, ('peer', 'second'), False, budget=2)
    exercise(binary, ('peer', 'second'), False)
