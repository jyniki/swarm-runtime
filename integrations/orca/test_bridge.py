#!/usr/bin/env python3
"""Offline end-to-end probe for the persistent Orca stdio launcher."""
import json
import subprocess
import tempfile
import uuid
from pathlib import Path
from install_demo import install


def rpc(method,**params):
    req=dict(jsonrpc='2.0',id=1,method=method,params=params)
    raw=subprocess.check_output([launcher],input=json.dumps(req)+'\n',text=True,timeout=35)
    assert len(raw.splitlines())==1,raw
    return json.loads(raw)['result']


with tempfile.TemporaryDirectory() as tmp:
    root=Path(tmp)/'pilot'
    launcher=install(root,Path(__file__).resolve().parents[2]/'bin/swarmctl')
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

    import socket
    marker=root/'shared.port'
    with socket.socket() as sock:
        sock.bind(('127.0.0.1',0))
        marker.write_text(str(sock.getsockname()[1]));marker.chmod(0o600)
        denied=dict(jsonrpc='2.0',id=2,method='tools/call',params={'name':'demo_start','arguments':{'conversation':'no-fallback'}})
        def fail_closed():
            answer=json.loads(subprocess.check_output([launcher],input=json.dumps(denied)+'\n',text=True,timeout=10))
            assert 'error' in answer and len(list((root/'state/runs').iterdir()))==1
        fail_closed()
        marker.write_text('1234@host')
        fail_closed()
        marker.unlink();marker.symlink_to(root/'state/config.json');fail_closed()
        print('PASS: unreachable shared coordinator, malformed port and symlink never start a standalone run')


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)/'native'
    launcher = install(root, Path(__file__).resolve().parents[2]/'bin/swarmctl')
    host = root/'orca-fixture'
    host.write_text("""#!/usr/bin/env python3
import sys
from pathlib import Path
assert sys.argv[1] == 'bot'
args = sys.argv[3:]
assert args[-3:] == ['--environment', 'local', '--json']
if sys.argv[2] == 'chats':
    assert args[0:2] == ['--bot', 'demo']
print(Path(__file__).with_name(sys.argv[2]+'.json').read_text())
""")
    host.chmod(0o700)
    bot, a, b = (str(uuid.uuid4()) for _ in range(3))
    def context(*ids, owner=bot, closed=False):
        rows = [dict(self=True, id=i, closed=closed, title='same title') for i in ids]
        rows.append(dict(self=False, id=a, closed=False, home=True))
        (root/'chats.json').write_text(json.dumps(dict(ok=True, result=dict(bot='demo',chats=rows))))
        (root/'list.json').write_text(json.dumps(dict(ok=True, result=dict(bots=[dict(id=owner,name='demo')]))))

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
            assert tool('demo_start',conversation=b)['isError']
            first = json.loads(tool('demo_start')['content'][0]['text'])
            context(b)
            assert tool('demo_status')['isError']
            second = json.loads(tool('demo_start')['content'][0]['text'])
            assert first['verified'] and second['verified'] and first['run_id'] != second['run_id']
            for ids, kw in [((),{}), ((a,b),{}), ((a,),dict(closed=True)), ((a,),dict(owner=b))]:
                context(*ids, **kw)
                for op in ('demo_start','demo_status'):
                    assert tool(op)['isError']
            context(a)
            assert json.loads(tool('demo_start')['content'][0]['text'])['run_id']==first['run_id']
            assert len(list((root/'state/runs').iterdir()))==2
            print('PASS: simulated Orca self chat switched on one stdio connection; no stale, closed, ambiguous or wrong-bot binding')
        finally:
            proc.stdin.close()
            proc.wait(timeout=10)
