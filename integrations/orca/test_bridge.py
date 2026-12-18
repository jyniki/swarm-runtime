#!/usr/bin/env python3
"""Offline end-to-end probe for the persistent Orca stdio launcher."""
import json
import subprocess
import tempfile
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
