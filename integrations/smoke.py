#!/usr/bin/env python3
"""Offline end-to-end check: CLI, MCP, HTTP/SSE, reconnection and duplicate events."""
import http.client,json,socket,subprocess,sys,tempfile,time
from pathlib import Path
from fixture import binary, fixture_env
exe=binary(sys.argv[1] if len(sys.argv)>1 else None)
with tempfile.TemporaryDirectory(prefix='runtime-check-') as tmp:
    root=Path(tmp).resolve();src=root/'sample';src.mkdir();data=root/'state'
    with socket.socket() as sock:
        sock.bind(('127.0.0.1',0));port=sock.getsockname()[1]
    env=fixture_env(root,data,port)
    def run(*a,raw='',check=True):
        p=subprocess.run(a,cwd=src,env=env,text=True,input=raw,capture_output=True,timeout=30)
        if check and p.returncode:raise RuntimeError(p.stderr)
        return p.stdout
    def start():
        p=subprocess.Popen([exe,'serve'],cwd=src,env=env)
        for _ in range(50):
            if run(exe,'health',check=False):return p
            time.sleep(.1)
        p.terminate();p.wait(timeout=6);raise RuntimeError('unable to start coordinator')
    run('git','init','-q');(src/'file').write_text('base')
    run('git','add','file');run('git','-c','core.hooksPath=/dev/null','-c','commit.gpgsign=false','-c','user.name=check','-c','user.email=test@example.invalid','commit','-qm','base')
    run(exe,'init','--project',str(src));cf=data/'config.json';c=json.loads(cf.read_text());c.update(roots=[],worktrees=str(root/'worktrees'),workspace='git',actions={'edit':['sh','-c','printf change > file']},checks={'check':['sh','-c','grep change file']});cf.write_text(json.dumps(c))
    p=start()
    try:
        q=json.dumps(dict(goal='test execution',commander='manual',project='sample',tasks=[dict(id='edit',goal='change',write=['file'],action='edit')],checks=['check'],source='multica',reference='demo-1'))
        rid=json.loads(run(exe,'submit','-','--key','same-command',raw=q))['id'];r=json.loads(run(exe,'wait',rid,'15'));assert r['state']=='awaiting_review'
        assert Path(r['delivery'],'file').read_text()=='change' and (src/'file').read_text()=='base'
        evidence=json.loads(run(exe,'evidence',rid))
        assert evidence['run_id']==rid and evidence['configured_checks_passed'] and evidence['worker_calls']==[]
        run(exe,'bind',rid,'orca','demo-2');run(exe,'bind',rid,'t3','demo-3');run(exe,'approve',rid,'verified')
        p.terminate();p.wait(timeout=10);p=start()
        assert json.loads(run(exe,'submit','-','--key','same-command',raw=q))['id']==rid
        for i,srcname in enumerate(['multica','orca','t3'],1):
            assert json.loads(run(exe,'list',srcname,'demo-'+str(i)))[0]['id']==rid
        msgs=[dict(jsonrpc='2.0',id=1,method='initialize',params={'protocolVersion':'2025-06-18'}),dict(jsonrpc='2.0',method='notifications/initialized'),dict(jsonrpc='2.0',id=2,method='tools/list'),dict(jsonrpc='2.0',id=3,method='tools/call',params={'name':'swarm_inspect','arguments':{'id':rid}})]
        results=[json.loads(x)['result'] for x in run(exe,'mcp',raw=''.join(json.dumps(v)+'\n' for v in msgs)).splitlines()];assert len(results)==3 and len(results[1]['tools'])>=10
        record=json.loads(results[2]['content'][0]['text']);assert record['state']=='ready' and len(record['attempts'])==2
        ev=json.loads(run(exe,'events',rid));httpc=http.client.HTTPConnection('127.0.0.1',port,timeout=4)
        httpc.request('GET',f'/v1/runs/{rid}/events',headers={'X-Swarm-Protocol':'swarm/2','X-Swarm-Instance':c['instance'],'Accept':'text/event-stream','Authorization':'Bearer '+(data/'api.token').read_text(),'Last-Event-ID':str(ev[-2]['seq'])})
        resp=httpc.getresponse();assert resp.status==200 and resp.readline().decode().strip()=='id: '+str(ev[-1]['seq']);resp.close();httpc.close()
        print('PASS: CLI, MCP, HTTP/SSE cursor, 3 source bindings, daemon restart, dedup, clean Git integration')
    finally:
        if p.poll() is None:p.terminate();p.wait(timeout=10)
