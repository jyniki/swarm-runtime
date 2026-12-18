"""Exercise read-only native coordinates against a private, synthetic coordinator."""
import json
import socket
import subprocess
import sys
import tempfile
import time
import uuid
from pathlib import Path

from fixture import binary, fixture_env
from orca.install_demo import install

BRIDGE = Path(__file__).resolve().with_name('workbench.py')


def check(root, ctl, env):
    repo = root / 'demo'

    def run(*args, ok=True, settings=env):
        result = subprocess.run(args, env=settings, cwd=repo, capture_output=True, text=True,
                                check=False, timeout=20)
        if not ok:
            assert result.returncode == 2 and not result.stdout, result
            return None
        assert result.returncode == 0, result.stderr
        return json.loads(result.stdout)

    # Isolate lookups from every host CLI. Only the legacy test may reach the
    # stub; its marker also catches accidental fallbacks on lookup failure.
    hosts = root / 'hosts'
    hosts.mkdir()
    for name in ('orca', 't3', 'multica'):
        host = hosts / name
        host.write_text('''#!/bin/sh
: > ../host-called
printf '%s\\n' '{"thread":{"threadId":"thread-1","projectId":"project-1"}}'
''')
        host.chmod(0o700)
    isolated = {**env, 'PATH': str(hosts), 'SWARMCTL': str(ctl)}

    def bridge(*args, ok=True):
        return run(sys.executable, '-B', BRIDGE, *args, ok=ok, settings=isolated)

    bot, chat, workspace, agent = (str(uuid.uuid4()) for _ in range(4))
    acp, profile = uuid.uuid4().hex[:24], 'ses_' + uuid.uuid4().hex
    t3 = ('t3', acp, '--environment', 'demo')
    orca = ('orca', chat, '--bot', bot)
    multica = ('multica', profile, '--environment', workspace, '--agent', agent)
    for args in (t3, orca, multica):
        bridge(*args, '--native', 'status', ok=False)
    assert not run(ctl, 'list')

    # Seed existing bindings and a T3-only follow-up outside workbench.py.
    session = (ctl, 'demo-session', 't3', 'demo', acp)
    first = run(*session, 'start')['run_id']
    run(ctl, 'wait', first, '15')
    run(ctl, 'demo-session', 'orca', 'orca-' + bot, chat, 'attach', first)
    run(ctl, 'demo-session', 'multica', workspace, agent + ':' + profile, 'attach', first)
    second = run(*session, 'new', 'event-2')['run_id']
    run(ctl, 'wait', second, '15')
    assert first != second

    def snapshot():
        return (run(ctl, 'list'), run(ctl, 'inspect', first), run(ctl, 'inspect', second))

    before = snapshot()
    for args, expected in ((orca, [first]), (multica, [first]), (t3, [second, first])):
        status = bridge(*args, '--native', 'status')
        assert status['run_id'] == expected[0] and status['verified']
        assert bridge(*args, '--native', 'history')['history'] == expected
        assert not bridge(*args, '--native', 'status', '--after', str(status['cursor']))['events']
    bridge(*orca, '--native', 'status', '--after', str(status['cursor']), ok=False)
    bridge('t3', acp, '--native', 'history', ok=False)  # different ACP namespace
    bridge('t3', 'mcp:' + chat, '--native', 'status', ok=False)
    bridge('orca', chat, '--bot', agent, '--native', 'status', ok=False)
    bridge('orca', 'same title', '--bot', bot, '--native', 'status', ok=False)
    bridge('multica', profile, '--environment', workspace, '--agent', bot, '--native', 'history', ok=False)
    bridge('multica', chat, '--environment', workspace, '--agent', agent, '--native', 'status', ok=False)
    for flags in (('--goal', 'never'), ('--bind', first), ('--project', 'demo'), ('--event', 'event'),
                  ('--list',), ('--after', '-1'), ('--bot', bot)):
        bridge(*t3, '--native', 'status', *flags, ok=False)
    assert not (root / 'host-called').exists()
    assert snapshot() == before
    print('PASS: 3 native Demo identities, exact history, cursor and isolation, no host lookup or mutation')

    hint = bridge('t3', 'thread-1')
    assert (root / 'host-called').is_file()
    assert hint['project_hint'] == 'project-1' and json.loads(hint['ref']) == ['local', 'thread', 'thread-1']
    assert bridge('t3', 'thread-1', '--list') == []
    print('PASS: legacy CLI record read remains distinct from native ACP bindings')


def main():
    exe = binary(sys.argv[1] if len(sys.argv) > 1 else None)
    with tempfile.TemporaryDirectory(prefix='swarm-identities-') as tmp:
        root = Path(tmp).resolve() / 'pilot'
        install(root, exe)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            env = fixture_env(root, root / 'state', sock.getsockname()[1])
        proc = subprocess.Popen([exe, 'serve'], cwd=root / 'demo', env=env)
        try:
            for _ in range(100):
                if proc.poll() is not None:
                    raise RuntimeError('Demo coordinator exited')
                with socket.socket() as client:
                    client.settimeout(.1)
                    if client.connect_ex(('127.0.0.1', int(env['SWARM_ADDR'].split(':')[1]))) == 0:
                        break
                time.sleep(.05)
            else:
                raise TimeoutError('Demo startup')
            check(root, exe, env)
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()


if __name__ == '__main__':
    main()
