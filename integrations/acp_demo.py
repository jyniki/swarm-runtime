"""Run a disposable ACP session, optionally in a real T3 Code host, with no model calls."""

import argparse
import json
import os
from pathlib import Path
import select
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack, contextmanager

from fixture import fixture_env

BASE = Path(__file__).resolve().parents[1] / 'examples/swarm-demo'


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def check_turn(reply, rid):
    if 'SWARM_OK' not in reply or rid not in reply:
        raise ValueError('Expected a verified Demo result for the original Run')


@contextmanager
def provider(ctl, repo, env):
    with subprocess.Popen(
        [ctl, 'acp', '--demo'], cwd=repo, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE
    ) as process:
        try:
            yield ACP(process).request
        finally:
            process.stdin.close()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                raise
        if process.returncode:
            raise RuntimeError('ACP provider failed to exit cleanly')


class ACP:
    def __init__(self, process):
        self.process = process
        self.buffer = b''
        self.seq = 0
        self.deadline = time.monotonic() + 25

    def receive(self):
        stream = self.process.stdout
        while b'\n' not in self.buffer:
            remaining = self.deadline - time.monotonic()
            if remaining <= 0 or not select.select([stream], [], [], remaining)[0]:
                raise TimeoutError('ACP timed out')
            chunk = os.read(stream.fileno(), 65536)
            if not chunk:
                raise RuntimeError('ACP exited before replying')
            self.buffer += chunk
        line, self.buffer = self.buffer.split(b'\n', 1)
        return json.loads(line)

    def request(self, method, **params):
        self.seq += 1
        envelope = dict(jsonrpc='2.0', id=self.seq, method=method, params=params)
        self.process.stdin.write(json.dumps(envelope).encode() + b'\n')
        self.process.stdin.flush()
        updates = []
        while True:
            msg = self.receive()
            if msg.get('jsonrpc') != '2.0' or 'error' in msg:
                raise ValueError(f'ACP rejected {method}')
            if msg.get('id') == self.seq:
                return msg['result'], updates
            if msg.get('method') != 'session/update' or msg['params']['sessionId'] != params.get('sessionId'):
                raise ValueError('Unexpected ACP response or session')
            updates.append(msg['params']['update'])


def protocol(ctl, repo, env, inspect):
    sid = rid = attempts = None
    for restore in (False, True):
        with provider(ctl, repo, env) as request:
            init, _ = request('initialize', protocolVersion=1)
            assert init['protocolVersion'] == 1 and init['agentCapabilities']['loadSession'] is True
            if restore:
                _, history = request('session/load', sessionId=sid, cwd=str(repo))
                assert any(
                    u['sessionUpdate'] == 'user_message_chunk' and u['content']['text'] == '/check'
                    for u in history
                )
                check_turn(agent_text(history), rid)
            else:
                session, _ = request('session/new', cwd=str(repo))
                sid = session['sessionId']
                assert sid and session['models']['currentModelId'] == 'swarm'
            result, updates = request(
                'session/prompt',
                sessionId=sid,
                prompt=[dict(type='text', text='/status' if restore else '/check')],
            )
            assert result['stopReason'] == 'end_turn'
            if not restore:
                rid, attempts = inspect()
                assert any(
                    u['sessionUpdate'] == 'plan' and u['entries'][0]['status'] == 'completed' for u in updates
                )
            else:
                assert not any(u['sessionUpdate'] in ('plan', 'tool_call', 'tool_call_update') for u in updates)
            check_turn(agent_text(updates), rid)
    return rid, attempts


def agent_text(updates):
    return ''.join(u['content']['text'] for u in updates if u['sessionUpdate'] == 'agent_message_chunk')


def exercise(executable, *, host=False, controls=None, interop=None):
    if not __debug__:
        raise SystemExit('Run the Demo with Python assertions enabled')
    ctl = str(Path(executable).absolute())
    if not Path(ctl).is_file() or not os.access(ctl, os.X_OK):
        raise SystemExit('Specify a Runtime executable with --bin')
    t3 = shutil.which('t3') if host else None
    if host and not t3:
        raise SystemExit('Install T3 Code or omit --t3 for the standalone ACP check')
    with tempfile.TemporaryDirectory(prefix='swarm-demo-') as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        repo = root / 'demo'
        repo.mkdir()
        for name in ('intervals.py', 'verify.py'):
            shutil.copyfile(BASE / 'app' / name, repo / name)
        state, t3dir = root / 'swarm', root / 't3'
        swarmport = port()
        env = fixture_env(root, state, swarmport)
        env.update(
            XDG_CONFIG_HOME=str(root / 'cfg'),
            T3CODE_HOME=str(t3dir),
            HTTPS_PROXY='http://127.0.0.1:1',
            HTTP_PROXY='http://127.0.0.1:1',
        )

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
                    with socket.create_connection(('127.0.0.1', port_number), 0.2):
                        return proc
                except OSError:
                    time.sleep(0.1)
            raise RuntimeError('service startup failed')

        def launch_t3():
            tcp = port()
            proc = start(
                tcp, t3, '--base-dir', t3dir, '--host', '127.0.0.1', '--port', str(tcp), '--no-browser'
            )
            for _ in range(16):
                if (
                    cmd(
                        t3, 'thread', 'list', '--base-dir', t3dir, '--project', repo, '--json', ok=False
                    ).returncode
                    == 0
                ):
                    return proc, tcp
                time.sleep(0.25)
            raise RuntimeError('T3 CLI did not become ready')

        cmd('git', 'init', '-q')
        cmd('git', 'add', '--', 'intervals.py', 'verify.py')
        cmd(
            'git',
            '-c',
            'user.name=Demo',
            '-c',
            'user.email=demo@example.invalid',
            '-c',
            'commit.gpgsign=false',
            '-c',
            'core.hooksPath=/dev/null',
            'commit',
            '-qm',
            'demo',
        )
        cmd(ctl, 'init', '--project', repo)
        cf = state / 'config.json'
        c = json.loads(cf.read_text())
        verify = [sys.executable, '-B', 'verify.py']
        c.update(
            roots=[],
            demo_sessions=True,
            actions={'verify': verify},
            checks={'verify': verify},
            workspace='git',
            worktrees=str(root / 'trees'),
            require_checks=True,
        )
        if controls:
            c['actions']['verify'] = controls.gated_worker(root)
        cf.write_text(json.dumps(c))
        start(swarmport, ctl, 'serve')

        def inspect():
            (row,) = json.loads(cmd(ctl, 'list').stdout)
            assert row['state'] == 'awaiting_review'
            attempts = json.loads(cmd(ctl, 'inspect', row['id']).stdout)['attempts']
            assert [(a['kind'], a['status']) for a in attempts] == [('worker', 'done'), ('integration', 'done')]
            return row['id'], attempts

        if not host:
            rid, attempts = protocol(ctl, repo, env, inspect)
        else:
            d = t3dir / 'userdata'
            d.mkdir(parents=True, exist_ok=True)
            registration = {
                'driver': 'acpRegistry',
                'displayName': 'Swarm Demo',
                'enabled': True,
                'config': {
                    'source': 'local',
                    'enabled': True,
                    'commandPath': ctl,
                    'commandArgs': ['acp', '--demo'],
                    'customModels': ['swarm'],
                },
            }
            providers = {'swarm-demo': registration}
            if controls:
                providers['swarm-deny'], trap = controls.denial_provider(root, ctl, c, stack)
            (d / 'settings.json').write_text(json.dumps({'providerInstances': providers}))
            cmd(t3, 'project', 'add', str(repo), '--title', 'Swarm Demo', '--base-dir', t3dir)
            server, tcp = launch_t3()
            first = json.loads(
                cmd(
                    t3,
                    'thread',
                    'start',
                    repo,
                    'SWARM_DEMO_CHECK',
                    '--title',
                    'Swarm demo',
                    '--provider',
                    'swarm-demo',
                    '--model',
                    'swarm',
                    '--wait',
                    '--json',
                    '--base-dir',
                    t3dir,
                ).stdout
            )
            rid, attempts = inspect()
            check_turn(first['reply'], rid)
            if interop:
                interop(ctl, env, rid)
            tid = first['threadId']
            for restart in (False, True):
                if restart:
                    stop(server)
                    server, tcp = launch_t3()
                again = json.loads(
                    cmd(
                        t3, 'thread', 'send', tid, 'SWARM_DEMO_STATUS', '--wait', '--json', '--base-dir', t3dir
                    ).stdout
                )
                check_turn(again['reply'], rid)
        assert inspect() == (rid, attempts)
        assert not cmd('git', 'status', '--porcelain').stdout.strip()
        if controls:
            controls.verify(root, repo, t3, t3dir, tcp, ctl, cmd, server, stop, launch_t3, trap, tid, rid)
            assert not cmd('git', 'status', '--porcelain').stdout.strip()
        return dict(
            provider='t3' if host else 'acp',
            models='synthetic',
            counts=[1, 1, 1],
            run_id=rid,
            state='awaiting_review',
            restored=True,
            source_clean=True,
        )


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--bin', type=Path, required=True, help='swarm or swarmctl from the same build')
    parser.add_argument(
        '--t3', action='store_true', help='Run in an isolated T3 Code host instead of the stdio probe'
    )
    args = parser.parse_args()
    print(json.dumps(exercise(args.bin, host=args.t3)))
