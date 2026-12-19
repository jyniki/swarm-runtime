"""Optional T3 v2 host controls exercised only by the throwaway test_t3.py fixture."""
import http.client
import json
import os
import select
import socket
import subprocess
import sys
import time
import uuid
from contextlib import closing

import websocket

PERMIT_SECONDS = 3


def gated_worker(root):
    # A file barrier makes the cancellation test independent of machine speed.
    script = root / 'wait.py'
    script.write_text('''from pathlib import Path
import os, sys, time
hold = Path(__file__).with_name('hold')
if hold.exists():
    hold.with_name('started').write_text(str(os.getpid()))
    for _ in range(600):
        if not hold.exists():
            break
        time.sleep(.05)
    else:
        raise SystemExit('test gate timed out')
os.execv(sys.executable, [sys.executable, '-B', 'verify.py'])
''')
    return [sys.executable, '-B', str(script)]


def denial_provider(root, ctl, config, stack):
    # Even an accidental allow can only hit this private, non-serving socket.
    trap = stack.enter_context(socket.socket())
    trap.bind(('127.0.0.1', 0))
    trap.listen()
    trap.setblocking(False)
    state = root / 'deny'
    env = dict(HOME=str(root), PATH=os.environ['PATH'], SWARM_HOME=str(state),
               GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')
    subprocess.run([ctl, 'init', '--project', str(root/'demo')], env=env,
                   check=True, stdout=subprocess.DEVNULL, timeout=8)
    args = [f'SWARM_HOME={state}', f'SWARM_ADDR=127.0.0.1:{trap.getsockname()[1]}',
            ctl, 'acp', '--project', 'demo', '--allow-runs', '--wait', f'{PERMIT_SECONDS}s']
    return {'driver': 'acpRegistry', 'displayName': 'Swarm denial test', 'enabled': True,
                'config': {'source': 'local', 'enabled': True, 'commandPath': '/usr/bin/env',
                            'commandArgs': args, 'customModels': ['swarm']}}, trap


def connect(tcp, credential):
    origin = f'http://127.0.0.1:{tcp}'
    with closing(http.client.HTTPConnection('127.0.0.1', tcp, timeout=5)) as conn:
        conn.request('POST', '/api/auth/browser-session', json.dumps({'credential': credential}),
                     {'origin': origin, 'content-type': 'application/json'})
        resp = conn.getresponse()
        if resp.status != 200:
            raise RuntimeError(f'Temporary T3 session failed ({resp.status})')
        cookie = resp.getheader('set-cookie').split(';', 1)[0]
        resp.read()
    return websocket.create_connection(f'ws://127.0.0.1:{tcp}/ws?orchestrationProtocol=2',
                                       cookie=cookie, origin=origin, timeout=5, http_no_proxy=['127.0.0.1'])


def until(read, check, timeout=10):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        value = read()
        if check(value):
            return value
        time.sleep(.1)
    raise AssertionError(f'T3 condition timed out: {str(value)[:500]}')


def stopped(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return True
    return False


def verify(root, repo, t3, t3dir, tcp, ctl, cmd, server, stop, launch_t3, trap, first_tid, first_rid):
    def cli(*args):
        return json.loads(cmd(t3, *args, '--json', '--base-dir', t3dir).stdout)

    def runs():
        return json.loads(cmd(ctl, 'list').stdout)

    def thread(tid):
        return cli('thread', 'show', tid)['thread']

    def send(tid, text):
        return cli('thread', 'send', tid, text, '--wait')['reply']

    def slow_run():
        previous = {r['id'] for r in runs()}
        (root / 'started').unlink(missing_ok=True)
        (root / 'hold').touch()
        host = cli('thread', 'start', repo, 'SWARM_DEMO_CHECK', '--title', 'Hold',
                   '--provider', 'swarm-demo', '--model', 'swarm')
        until(lambda: (root / 'started').is_file() and (root / 'started').read_text(), bool)
        row, = [r for r in runs() if r['id'] not in previous]
        assert row['state'] == 'running', row
        return host, row['id']

    def inspect(rid):
        return json.loads(cmd(ctl, 'inspect', rid).stdout)

    def wait_state(rid, state):
        return until(lambda: inspect(rid), lambda r: r['state'] == state)

    seq = 0

    def rpc(name, **params):
        nonlocal seq
        seq += 1
        ws.send(json.dumps({'_tag': 'Request', 'id': str(seq), 'tag': 'orchestration.' + name,
                                'payload': params, 'headers': []}))
        reply = json.loads(ws.recv())
        assert reply.get('requestId') == str(seq) and reply['exit']['_tag'] == 'Success', str(reply)[:500]
        return reply['exit']['value']

    def dispatch(op, tid, **params):
        rpc('dispatchCommand', type=op, threadId=tid, commandId=str(uuid.uuid4()), **params)

    # The CLI does not expose interrupt/decline. Use the host's orchestration RPC
    # with a one-use credential scoped to the new T3 fixture, never a user profile.
    pair = cli('auth', 'pairing', 'create', '--scope', 'orchestration:read',
               '--scope', 'orchestration:operate', '--ttl', '1m')
    with closing(connect(tcp, pair['credential'])) as ws:
        host, cancelled = slow_run()
        pid = int((root / 'started').read_text())
        assert not stopped(pid)
        dispatch('run.interrupt', host['threadId'], runId=host['runId'])
        row = wait_state(cancelled, 'cancelled')
        assert len(row['attempts']) == 1, row
        until(lambda: stopped(pid), bool)
        until(lambda: thread(host['threadId']), lambda v: v['status'] == 'interrupted')
        assert inspect(first_rid)['state'] == 'awaiting_review'
        (root / 'hold').unlink()
        print('PASS: explicit T3 interrupt cancelled only the active Worker, no integration')

        denied = str(uuid.uuid4())
        dispatch('thread.create', denied, projectId=host['projectId'], title='Decline only',
                 createdBy='user', creationSource='web', runtimeMode='approval-required',
                 interactionMode='default', branch=None, worktreePath=None,
                 modelSelection={'instanceId': 'swarm-deny', 'model': 'swarm'})
        target = thread(denied)
        assert target['runtimeMode'] == 'approval-required' and target['providerInstanceId'] == 'swarm-deny'
        dispatch('message.dispatch', denied, text='Synthetic denial test', attachments=[],
                 messageId=str(uuid.uuid4()), createdBy='user', creationSource='web',
                 dispatchMode={'type': 'start_immediately'})
        until(lambda: thread(denied), lambda v: v['pendingRequestCount'] == 1)
        status = rpc('getThreadProjection', threadId=denied)
        request, = status['runtimeRequests']
        assert request['kind'] == 'command' and request['status'] == 'pending'
        assert request['nativeRequestRef']['driver'] == 'acpRegistry'
        assert request['nativeRequestRef']['nativeId'].startswith('permit-')
        dispatch('runtime-request.respond', denied, requestId=request['id'], decision='decline')
        done = until(lambda: thread(denied), lambda v: not v['pendingRequestCount'] and not v['activeRunId'])
        assert done['status'] == 'cancelled'
        resolved, = rpc('getThreadProjection', threadId=denied)['runtimeRequests']
        assert resolved['id'] == request['id'] and resolved['status'] == 'resolved'
        assert resolved['decision'] == 'decline'
        assert not select.select([trap], [], [], 0)[0], 'Request after explicit rejection'
        assert len(runs()) == 2
        print('PASS: T3 explicit decline resolved the ACP permission; zero runtime connections')

        # T3 can still show a pending card after the provider's deadline. A
        # recorded accept on that card is not evidence that a goal was sent.
        dispatch('message.dispatch', denied, text='Expire before approval', attachments=[],
                 messageId=str(uuid.uuid4()), createdBy='user', creationSource='web',
                 dispatchMode={'type': 'start_immediately'})
        until(lambda: thread(denied), lambda v: v['pendingRequestCount'] == 1)
        requests = rpc('getThreadProjection', threadId=denied)['runtimeRequests']
        pending, = [r for r in requests if r['status'] == 'pending']
        assert pending['id'] != request['id'] and pending['nativeRequestRef']['driver'] == 'acpRegistry'
        time.sleep(PERMIT_SECONDS + 1)
        if thread(denied)['pendingRequestCount']:
            dispatch('runtime-request.respond', denied, requestId=pending['id'], decision='accept')
        done = until(lambda: thread(denied), lambda v: not v['pendingRequestCount'] and not v['activeRunId'])
        assert done['status'] == 'cancelled'
        assert not select.select([trap], [], [], 0)[0], 'Request after permission expiry'
        assert len(runs()) == 2
        print('PASS: expired T3 approval cancelled the turn; zero runtime connections')

    host, detached = slow_run()
    stop(server)
    assert inspect(detached)['state'] == 'running'
    (root / 'hold').unlink()
    row = wait_state(detached, 'awaiting_review')
    assert len(row['attempts']) == 2
    launch_t3()
    latest = send(host['threadId'], 'SWARM_DEMO_STATUS')
    assert detached in latest and 'SWARM_OK' in latest, latest
    assert len(runs()) == 3
    assert inspect(cancelled)['state'] == 'cancelled'
    print('PASS: stopping T3 mid-run detached; worker completed and original T3 thread recovered')

    created = send(first_tid, '/new')
    new, = [r['id'] for r in runs() if r['id'] not in (cancelled, detached, first_rid)]
    assert new in created and 'SWARM_OK' in created
    history = send(first_tid, '/history')
    assert new in history and first_rid in history and cancelled not in history and detached not in history
    assert first_rid in send(first_tid, '/use ' + first_rid)
    latest = send(first_tid, '/status')
    assert first_rid in latest and new not in latest and 'SWARM_OK' in latest
    assert len(runs()) == 4 and len(inspect(first_rid)['attempts']) == len(inspect(new)['attempts']) == 2
    print('PASS: T3 /new, /history, /use and /status isolated across threads after restart')
