#!/usr/bin/env python3
"""Demo-only ACP provider. Only the runner's synthetic repo and fixed check are allowed."""
import json, os, sys, subprocess, uuid, time
from pathlib import Path

settings=json.loads(Path(sys.argv[1]).read_text())
repo=Path(settings['repo']).resolve()
env=dict(os.environ,SWARM_HOME=settings['state'],SWARM_ADDR=settings['addr'])
assert repo.parent.resolve()==Path(sys.argv[1]).resolve().parent and repo.name=='demo'

def ctl(*args,payload=None):
    r=subprocess.run([settings['ctl'],*args],cwd=repo,env=env,input=payload,capture_output=True,text=True,timeout=25,check=True)
    return json.loads(r.stdout)

def send(**msg):print(json.dumps(dict(jsonrpc='2.0',**msg)),flush=True)
def answer(sid,text):
    send(method='session/update',params=dict(sessionId=sid,update=dict(sessionUpdate='agent_message_chunk',content=dict(type='text',text=text))))

def run(sid):
    task=dict(project='demo',goal='Verify synthetic interval union',commander='manual',mode='local',source='t3',reference=sid,tasks=[dict(id='verify',action='verify',goal='Check against integer oracle')],checks=['verify'])
    r=ctl('submit','-','--key','demo-'+sid,payload=json.dumps(task));rid=r['id']
    for _ in range(100):
        r=ctl('inspect',rid)
        if r['state'] in ('blocked','cancelled','awaiting_review','ready'):break
        time.sleep(.1)
    if r['state']!='awaiting_review' or not all('100 cases passed' in a['result'].get('text','') for a in r['attempts']):raise ValueError('Verification incomplete')
    return f'SWARM_OK run={rid} 100 cases passed; integration verified; awaiting_review'

sessions={}
for line in sys.stdin:
    req=json.loads(line);m=req.get('method','');p=req.get('params',{})
    with open(repo.parent/'methods.txt','a') as f:print(m,file=f)
    if 'id' not in req:continue
    try:
        if m=='initialize':result=dict(protocolVersion=1,agentInfo=dict(name='swarm-demo',title='Swarm Demo',version='0.1.0'),authMethods=[],agentCapabilities={})
        elif m=='session/new':
            sid=uuid.uuid4().hex;sessions[sid]=Path(p['cwd']).resolve()
            result=dict(sessionId=sid,models=dict(currentModelId='swarm',availableModels=[dict(modelId='swarm',name='Swarm')]))
        elif m in ('session/set_model','session/set_mode'):result={}
        elif m=='session/prompt':
            sid=p['sessionId'];msg=' '.join(c.get('text','') for c in p.get('prompt',[]))
            if sessions.get(sid)!=repo or 'SWARM_DEMO_CHECK' not in msg:raise ValueError('Only the demo checkout and test command are accepted')
            answer(sid,run(sid));result=dict(stopReason='end_turn')
        else:send(id=req['id'],error=dict(code=-32601,message='Unsupported'));continue
        send(id=req['id'],result=result)
    except Exception as e:send(id=req['id'],error=dict(code=-32603,message=str(e)[:240]))
