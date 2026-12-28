#!/usr/bin/env python3
"""Offline end-to-end probe for the persistent Orca stdio launcher."""
import hashlib
import json
import os
import socket
import subprocess
import sys
import tempfile
import time
import uuid
from pathlib import Path
from install_demo import install


BINARY = Path(__file__).resolve().parents[2]/'bin/swarmctl'
VERSION = subprocess.check_output([BINARY, 'version'], text=True).strip()


def rejected(binary, root, message):
    try:
        install(root, binary)
    except SystemExit as exc:
        assert message in str(exc), exc
    else:
        raise AssertionError('unexpected Runtime accepted')
    assert not root.exists()
    assert not list(root.parent.glob('.'+root.name+'.install-*'))


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)/'pilot'
    old = Path(tmp)/'swarmctl'
    for version in ('1.1.0-rc.1', '4.0.0-alpha.1', '4.invalid'):
        old.write_text(f'#!/bin/sh\necho {version}\n')
        old.chmod(0o700)
        rejected(old, root, 'requires Swarm Runtime')
    print('PASS: Orca Demo installer rejects mismatched Runtime versions before initialization')

    for field, value in [('commander_adapter', 'invalid'), ('controller', {}), ('provider_version', 'native/4'),
                         ('classifier', 'external'), ('provider_version', None)]:
        old.write_text('#!'+sys.executable+f'''
import json, os, subprocess, sys
from pathlib import Path
command = [{str(BINARY)!r}, *sys.argv[1:]]
if sys.argv[1] == 'version':
    print({VERSION!r})
elif sys.argv[1] == 'init':
    subprocess.run(command, check=True)
    if {field!r} == 'commander_adapter':
        path = Path(os.environ['SWARM_HOME'])/'config.json'
        path.write_text(json.dumps(dict(json.loads(path.read_text()), commander_adapter={value!r})))
elif sys.argv[1] == 'route-check':
    probe = subprocess.run(command, capture_output=True)
    data = json.loads(probe.stdout)
    data['routing'][{field!r}] = {value!r}
    print(json.dumps(data))
    sys.exit(probe.returncode)
else:
    raise SystemExit(2)
''')
        old.chmod(0o700)
        rejected(old, root, 'current Orca Demo contract')
    print('PASS: wrong agent bindings, policy or classifier rejected without partial installation')

    root.symlink_to(Path(tmp)/'elsewhere')
    rejected(BINARY, root, 'existing installation')
    assert root.is_symlink()


def rpc(method,**params):
    req=dict(jsonrpc='2.0',id=1,method=method,params=params)
    raw=subprocess.check_output([launcher],input=json.dumps(req)+'\n',text=True,timeout=35)
    assert len(raw.splitlines())==1,raw
    return json.loads(raw)['result']


with tempfile.TemporaryDirectory() as tmp:
    root=Path(tmp)/'pilot'
    launcher=install(root,Path(__file__).resolve().parents[2]/'bin/swarmctl')
    manifest=json.loads((root/'runtime-manifest.json').read_text())
    assert manifest['version'] == VERSION and manifest['swarmctl_sha256'] == hashlib.sha256(BINARY.read_bytes()).hexdigest()
    assert manifest['protocol']=='swarm/6' and manifest['policy']=='native/5'
    assert manifest['controller'] == dict(agent='codex', protocol='responses')
    assert manifest['worker'] == dict(agent='jcode', protocol='chat/completions')
    binary = root/'swarmctl'
    binary.rename(root/'original')
    binary.write_text('#!/bin/sh\ntouch called\necho 1.1.0\n')
    binary.chmod(0o700)
    request = dict(jsonrpc='2.0', id=1, method='tools/list')
    def refuse_drift():
        response = subprocess.check_output([launcher], input=json.dumps(request)+'\n', text=True, timeout=5)
        assert json.loads(response)['error']['code'] == -32603
        assert not (root/'demo/called').exists() and not (root/'call.lock').exists()
    refuse_drift()
    (root/'original').replace(binary)
    record = root/'runtime-manifest.json'
    record.unlink()
    refuse_drift()
    record.write_text(json.dumps(dict(manifest, policy='native/4')))
    refuse_drift()
    record.write_text(json.dumps(manifest))
    print('PASS: replaced binary, absent manifest and old policy rejected before invocation')
    init=rpc('initialize',protocolVersion='2025-06-18')
    assert init['serverInfo']['name']=='swarm' and 'demo_status' in init['instructions']
    tools={x['name']:x for x in rpc('tools/list')['tools']}
    assert tools.keys()=={'demo_start','demo_status'}
    assert tools['demo_status']['annotations']['readOnlyHint'] is True
    assert tools['demo_start']['annotations']['readOnlyHint'] is False
    assert '进度' in tools['demo_status']['description']
    assert rpc('tools/call',name='demo_status',arguments={'conversation':'alpha'})['isError']
    assert not list((root/'state'/'runs').glob('*'))
    assert rpc('tools/call',name='swarm_run',arguments={'project':'blocked'})['isError']
    ids=set()
    for name in ['demo_start','demo_status','demo_start']:
        row=rpc('tools/call',name=name,arguments={'conversation':'alpha'})
        view=json.loads(row['content'][0]['text'])
        assert view['verified'] and view['state']=='awaiting_review'
        ids.add(view['run_id'])
    assert len(ids)==1
    assert rpc('tools/call',name='demo_status',arguments={'conversation':'beta'})['isError']
    print('PASS: isolated demo; 2 tools; one result per request; persistent run; unknown session rejected')

    marker=root/'shared.port'
    with socket.socket() as sock:
        sock.bind(('127.0.0.1',0))
        marker.write_text(str(sock.getsockname()[1]));marker.chmod(0o600)
        denied=dict(jsonrpc='2.0',id=2,method='tools/call',params={'name':'demo_start','arguments':{'conversation':'no-fallback'}})
        def fail_closed():
            answer=json.loads(subprocess.check_output([launcher],input=json.dumps(denied)+'\n',text=True,timeout=10))
            assert 'error' in answer and len(list((root/'state/runs').iterdir()))==1
        fail_closed()
        sock.listen()
        fail_closed()
        marker.write_text('1234@host')
        fail_closed()
        marker.unlink();marker.symlink_to(root/'state/config.json');fail_closed()
        print('PASS: unreachable or unresponsive shared coordinator, malformed port and symlink never start a standalone run')


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)/'native'
    launcher = install(root, Path(__file__).resolve().parents[2]/'bin/swarmctl')
    host = root/'orca'
    host.write_text("""#!/usr/bin/env python3
import sys
from pathlib import Path
assert sys.argv[1] == 'bot' and sys.argv[3:] == ['--environment', 'local', '--json']
print(Path(__file__).with_name(sys.argv[2]+'.json').read_text())
""")
    host.chmod(0o700)
    bot, a, b = (str(uuid.uuid4()) for _ in range(3))
    # Discovery must work without a chat or grant and must not expose start by default.
    args = ['orca-mcp', '--bot', bot, '--project', 'demo']
    for control in (False, True):
        raw = subprocess.check_output([root/'swarmctl', *args] + (['--allow-runs'] if control else []),
                                      input=json.dumps(dict(jsonrpc='2.0', id=1, method='tools/list'))+'\n',
                                      env=dict(HOME=str(root), PATH=str(root)), text=True, timeout=5)
        tools = {t['name']:t for t in json.loads(raw)['result']['tools']}
        assert set(tools) == ({'goal_start', 'goal_status'} if control else {'goal_status'})
        assert '查看进度' in tools['goal_status']['description']
        assert tools['goal_status']['annotations']['readOnlyHint'] is True
        if control:
            assert tools['goal_start']['annotations']['readOnlyHint'] is False
    instance = str(uuid.uuid4())
    def context(*ids, owner=bot, closed=False, paused=False, extra=None, listed_by=instance, stale=False):
        rows = [dict(self=True, id=i, closed=closed, title='same title') for i in ids]
        rows.append(dict(self=False, id=str(uuid.uuid4()), closed=False, home=True))
        if stale:
            rows.append(dict(self=True, id=b, closed=True))
        bots = [dict(id=owner, name='demo', paused=paused)]
        if extra:
            bots.append(extra)
        for action, result, source in [('chats', dict(bot='demo', chats=rows), instance),
                                       ('list', dict(bots=bots), listed_by)]:
            (root/(action+'.json')).write_text(json.dumps(dict(ok=True, result=result, _meta={'runtimeId':source})))

    def check_identity(ok):
        # Same fixture for the Goal adapter and the fixed-action Demo bridge.
        unused = root/'no-runtime'
        result = subprocess.run([root/'swarmctl', 'orca-mcp', '--bot', bot, '--project', 'demo', '--check'],
                                env=dict(PATH=str(root)+os.pathsep+os.environ['PATH'], HOME=str(root),
                                         SWARM_HOME=str(unused)), text=True, capture_output=True, timeout=10)
        assert not unused.exists() and (result.returncode == 0) == ok, result.stderr
        if not ok:
            assert not result.stdout
            return
        row = json.loads(result.stdout)
        assert row['identity_verified'] and len(row['reference']) == 64
        return row['reference']

    def check_runtime():
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            address = '127.0.0.1:' + str(sock.getsockname()[1])
        env = dict(PATH=str(root)+os.pathsep+os.environ['PATH'], HOME=str(root),
                   SWARM_ADDR=address, SWARM_HOME=str(root/'state'), GIT_CONFIG_NOSYSTEM='1',
                   GIT_CONFIG_GLOBAL='/dev/null')

        def run(*params, body='', success=True):
            r = subprocess.run([root/'swarmctl', *params], input=body, cwd=root/'demo', env=env,
                               text=True, capture_output=True, timeout=12)
            assert (r.returncode == 0) == success, r.stderr
            return r.stdout if success else r.stderr

        def status():
            msg = dict(jsonrpc='2.0', id=1, method='tools/call', params=dict(name='goal_status', arguments={}))
            result = json.loads(run(*args, body=json.dumps(msg)+'\n'))['result']
            assert result['isError']
            return result['content'][0]['text']

        def probe():
            return run(*args, '--check-runtime', success=False)

        context(a)
        assert 'authorization_denied' in probe()
        run('orca', 'grant', 'demo')
        assert 'unavailable' in probe() and 'unavailable' in status()
        context(b, paused=True)
        assert 'inactive bot' in probe()
        context(a)
        with subprocess.Popen([root/'swarmctl', 'serve'], cwd=root/'demo', env=env,
                              stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as srv:
            try:
                for _ in range(100):
                    assert srv.poll() is None
                    try:
                        with socket.create_connection(('127.0.0.1', int(address.split(':')[1])), 0.2):
                            break
                    except OSError:
                        time.sleep(0.05)
                report = json.loads(run(*args, '--check-runtime'))
                assert report == dict(identity_verified=True, reference=check_identity(True),
                                      protocol='swarm/6', project='demo', control_granted=False,
                                      runtime_verified=True)
                assert 'no authorized goal in this chat' in status()
                assert not json.loads(run('list'))
                token = root/'state/api.token'
                original = token.read_bytes()
                try:
                    token.write_bytes(b'unrelated-test-instance-token')
                    assert 'instance_mismatch' in probe() and 'instance_mismatch' in status()
                finally:
                    token.write_bytes(original)
                subprocess.run(['git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid',
                                'commit', '-qm', 'change baseline', '--allow-empty'],
                               cwd=root/'demo', env=env, check=True)
                assert 'project_identity_mismatch' in probe() and 'project_identity_mismatch' in status()
                assert not json.loads(run('list'))
            finally:
                srv.terminate()
                srv.wait(timeout=10)

    check_runtime()
    print('PASS: native chat preflight distinguishes missing grant, unavailable Runtime, empty chat, wrong instance and changed baseline; zero runs')

    with subprocess.Popen([launcher, '--native-bot', bot, '--orca-cli', host],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
        def native(method, **params):
            proc.stdin.write(json.dumps(dict(jsonrpc='2.0', id=1, method=method, params=params))+'\n')
            proc.stdin.flush()
            return json.loads(proc.stdout.readline())['result']

        def tool(name, **args):
            return native('tools/call', name=name, arguments=args)

        try:
            assert 'Orca' in native('initialize')['instructions']
            for t in native('tools/list')['tools']:
                assert 'conversation' not in t['inputSchema']['properties']
                assert not t['inputSchema']['required']
            context(a)
            original = check_identity(True)
            assert tool('demo_start',conversation=b)['isError']
            first = json.loads(tool('demo_start')['content'][0]['text'])
            context(b)
            assert check_identity(True) != original
            assert tool('demo_status')['isError']
            second = json.loads(tool('demo_start')['content'][0]['text'])
            assert first['verified'] and second['verified'] and first['run_id'] != second['run_id']
            for ids, kw in [
                ((), {}), ((a,b), {}), ((a,), dict(closed=True)), ((a,), dict(owner=b)),
                ((a,), dict(paused=True)), ((a,), dict(paused=None)), ((a,), dict(stale=True)),
                ((a,), dict(extra=dict(id=b, name='demo', paused=False))),
                ((a,), dict(extra=dict(id=bot, name='other', paused=False))),
                ((a,), dict(listed_by=b)), ((a,), dict(listed_by=None)), (('not-a-uuid',), {}),
            ]:
                context(*ids, **kw)
                check_identity(False)
                for op in ('demo_start','demo_status'):
                    assert tool(op)['isError']
            instance = str(uuid.uuid4())  # Stable chat across a completed host restart.
            context(a, listed_by=instance)
            assert check_identity(True) == original
            assert json.loads(tool('demo_start')['content'][0]['text'])['run_id']==first['run_id']
            assert len(list((root/'state/runs').iterdir()))==2
            print('PASS: simulated Orca self chat switched on one stdio connection; no stale, closed, ambiguous or wrong-bot binding')
        finally:
            proc.stdin.close()
            proc.wait(timeout=10)
