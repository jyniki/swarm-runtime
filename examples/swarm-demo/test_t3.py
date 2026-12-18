"""Launch the Go ACP provider inside an actual isolated T3 Code instance."""
import json
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack
from pathlib import Path

from test_gateway import verify_mcp

BASE = Path(__file__).resolve().parent
CONTROLS = os.getenv('SWARM_TEST_T3_CONTROLS') == '1'


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


with tempfile.TemporaryDirectory(prefix='swarm-demo-') as tmp, ExitStack() as stack:
    root = Path(tmp).resolve()
    repo = root / 'demo'
    repo.mkdir()
    for name in ('intervals.py', 'verify.py'):
        shutil.copyfile(BASE / 'app' / name, repo / name)
    state, t3dir = root / 'swarm', root / 't3'
    swarmport = port()
    ctl = str(Path(os.getenv('SWARM_TEST_BIN', BASE.parents[1] / 'bin/swarmctl')).resolve(strict=True))
    t3 = shutil.which('t3')
    if not t3:
        raise RuntimeError('Install T3 before running this test')
    env = {'HOME': str(root), 'PATH': os.environ['PATH'], 'XDG_CONFIG_HOME': str(root / 'cfg'),
               'SWARM_HOME': str(state), 'SWARM_ADDR': f'127.0.0.1:{swarmport}', 'T3CODE_HOME': str(t3dir),
               'NO_PROXY': '127.0.0.1,localhost', 'HTTPS_PROXY': 'http://127.0.0.1:1', 'HTTP_PROXY': 'http://127.0.0.1:1',
               'GIT_CONFIG_GLOBAL': '/dev/null', 'GIT_CONFIG_NOSYSTEM': '1'}

    def cmd(*args, ok=True):
        r = subprocess.run(args, cwd=repo, env=env, text=True, capture_output=True, timeout=35, check=False)
        if ok and r.returncode:
            if args[1:3] == ('auth', 'pairing'):
                raise RuntimeError('Temporary T3 pairing failed')
            raise RuntimeError((args[1:3], r.stderr[-450:], r.stdout[-250:]))
        return r

    def stop(proc):
        if proc.poll() is None:
            os.killpg(proc.pid, signal.SIGTERM)
            try:
                proc.wait(timeout=7)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait()

    def start(port_number, *args):
        log = stack.enter_context((root / f'log-{port_number}').open('w'))
        proc = subprocess.Popen(args, cwd=repo, env=env, start_new_session=True, stdout=log, stderr=log)
        stack.callback(stop, proc)
        for _ in range(120):
            if proc.poll() is not None:
                break
            try:
                with socket.create_connection(('127.0.0.1', port_number), .2):
                    return proc
            except OSError:
                time.sleep(.1)
        raise RuntimeError('service startup failed')

    def launch_t3():
        tcp = port()
        proc = start(tcp, t3, '--base-dir', t3dir, '--host', '127.0.0.1', '--port', str(tcp), '--no-browser')
        for _ in range(16):
            if cmd(t3, 'thread', 'list', '--base-dir', t3dir, '--project', repo, '--json', ok=False).returncode == 0:
                return proc, tcp
            time.sleep(.25)
        raise RuntimeError('T3 CLI did not become ready')

    cmd('git', 'init', '-q')
    cmd('git', 'add', '--', 'intervals.py', 'verify.py')
    cmd('git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid', '-c', 'commit.gpgsign=false',
        '-c', 'core.hooksPath=/dev/null', 'commit', '-qm', 'demo')
    cmd(ctl, 'init', '--project', repo)
    cf = state / 'config.json'
    c = json.loads(cf.read_text())
    verify = [sys.executable, '-B', 'verify.py']
    c.update(roots=[], demo_sessions=True, actions={'verify':verify}, checks={'verify':verify},
             workspace='git', worktrees=str(root/'trees'), require_checks=True)
    if CONTROLS:
        import t3_controls
        c['actions']['verify'] = t3_controls.gated_worker(root)
    cf.write_text(json.dumps(c))
    start(swarmport, ctl, 'serve')
    d = t3dir / 'userdata'
    d.mkdir(parents=True, exist_ok=True)
    provider = {'driver': 'acpRegistry', 'displayName': 'Swarm Demo', 'enabled': True,
                    'config': {'source': 'local', 'enabled': True, 'commandPath': ctl,
                                'commandArgs': ['acp', '--demo'], 'customModels': ['swarm']}}
    providers = {'swarm-demo': provider}
    if CONTROLS:
        providers['swarm-deny'], trap = t3_controls.denial_provider(root, ctl, c, stack)
    (d / 'settings.json').write_text(json.dumps({'providerInstances': providers}))
    cmd(t3, 'project', 'add', str(repo), '--title', 'Swarm Demo', '--base-dir', t3dir)
    server, tcp = launch_t3()
    first = json.loads(cmd(t3, 'thread', 'start', repo, 'SWARM_DEMO_CHECK', '--title', 'Swarm demo',
                           '--provider', 'swarm-demo', '--model', 'swarm', '--wait', '--json', '--base-dir', t3dir).stdout)
    runs = json.loads(cmd(ctl, 'list').stdout)
    assert len(runs) == 1 and runs[0]['state'] == 'awaiting_review', first
    rid = runs[0]['id']
    assert 'SWARM_OK' in first['reply'] and rid in first['reply'], first
    verify_mcp(ctl, env, rid)
    tid = first['threadId']
    for restart in (False, True):
        if restart:
            stop(server)
            server, tcp = launch_t3()
        again = json.loads(cmd(t3, 'thread', 'send', tid, 'SWARM_DEMO_STATUS', '--wait', '--json', '--base-dir', t3dir).stdout)
        assert rid in again['reply'] and 'SWARM_OK' in again['reply'], again
    assert len(json.loads(cmd(ctl, 'list').stdout)) == 1
    assert len(json.loads(cmd(ctl, 'inspect', rid).stdout)['attempts']) == 2
    assert not cmd('git', 'status', '--porcelain').stdout.strip()
    print('PASS: T3 → Go ACP, 100 cases + integration, follow-up, host restart, same thread & Run, clean checkout')
    if CONTROLS:
        t3_controls.verify(root, repo, t3, t3dir, tcp, ctl, cmd, server, stop, launch_t3, trap, tid, rid)
        assert not cmd('git', 'status', '--porcelain').stdout.strip()
