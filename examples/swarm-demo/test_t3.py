#!/usr/bin/env python3
import json, os, pathlib, signal, socket, subprocess, sys, tempfile, time, shutil, contextlib
from pathlib import Path
from test_gateway import verify_mcp
BASE=Path(__file__).resolve().parent

def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1',0));return sock.getsockname()[1]

with tempfile.TemporaryDirectory(prefix='swarm-demo-') as tmp, contextlib.ExitStack() as stack:
    root=Path(tmp).resolve();repo=root/'demo';shutil.copytree(BASE/'app',repo)
    state=root/'swarm';t3dir=root/'t3';swarmport=port();t3port=port();ctl=str(BASE.parents[1]/'bin/swarmctl');t3=shutil.which('t3')
    assert Path(ctl).is_file() and t3, 'Install t3 and swarmctl first'
    env=dict(HOME=str(root),PATH=os.environ['PATH'],XDG_CONFIG_HOME=str(root/'cfg'),SWARM_HOME=str(state),SWARM_ADDR=f'127.0.0.1:{swarmport}',T3CODE_HOME=str(t3dir),NO_PROXY='127.0.0.1,localhost',HTTPS_PROXY='http://127.0.0.1:1',HTTP_PROXY='http://127.0.0.1:1')
    def cmd(*args,ok=True):
        r=subprocess.run(args,cwd=repo,env=env,text=True,capture_output=True,timeout=35)
        if ok and r.returncode:raise RuntimeError((args[1:3],r.stderr[-450:],r.stdout[-250:]))
        return r
    def stop(p):
        if p.poll() is None:
            os.killpg(p.pid,signal.SIGTERM)
            try:p.wait(timeout=7)
            except subprocess.TimeoutExpired:os.killpg(p.pid,signal.SIGKILL);p.wait()
    def start(port,*args):
        fp=stack.enter_context((root/f'log-{port}').open('w'));p=subprocess.Popen(args,cwd=repo,env=env,start_new_session=True,stdout=fp,stderr=fp);stack.callback(stop,p)
        for _ in range(120):
            if p.poll()!=None:break
            try:
                with socket.create_connection(('127.0.0.1',port),.2):return
            except OSError:time.sleep(.1)
        raise RuntimeError('startup failed')
    cmd('git','init','-q');cmd('git','add','--','intervals.py','verify.py');cmd('git','-c','user.name=Demo','-c','user.email=demo@example.invalid','-c','commit.gpgsign=false','-c','core.hooksPath=/dev/null','commit','-qm','demo')
    cmd(ctl,'init','--project',repo);cf=state/'config.json';c=json.loads(cf.read_text());verify=[sys.executable,'-B','verify.py'];c.update(roots=[],demo_sessions=True,actions={'verify':verify},checks={'verify':verify},workspace='git',worktrees=str(root/'trees'),require_checks=True);cf.write_text(json.dumps(c));start(swarmport,ctl,'serve')
    d=t3dir/'userdata';d.mkdir(parents=True,exist_ok=True);meta=root/'settings.json';meta.write_text(json.dumps(dict(repo=str(repo),state=str(state),addr=env['SWARM_ADDR'],ctl=ctl)))
    provider=dict(driver='acpRegistry',displayName='Swarm Demo',enabled=True,config=dict(source='local',enabled=True,commandPath=sys.executable,commandArgs=[str(BASE/'adapters/swarm_acp.py'),str(meta)],customModels=['swarm']))
    (d/'settings.json').write_text(json.dumps(dict(providerInstances={'swarm-demo':provider})))
    cmd(t3,'project','add',str(repo),'--title','Swarm Demo','--base-dir',t3dir)
    start(t3port,t3,'--base-dir',t3dir,'--host','127.0.0.1','--port',str(t3port),'--no-browser')
    for _ in range(8):
        if cmd(t3,'thread','list','--base-dir',t3dir,'--project',repo,'--json',ok=False).returncode==0:break
        time.sleep(.25)
    try:
        r=cmd(t3,'thread','start',repo,'SWARM_DEMO_CHECK','--title','Swarm demo','--provider','swarm-demo','--model','swarm','--wait','--json','--base-dir',t3dir)
        runs=json.loads(cmd(ctl,'list').stdout);assert len(runs)==1 and runs[0]['state']=='awaiting_review',r.stdout[-300:]
        assert 'SWARM_OK' in r.stdout and runs[0]['id'] in r.stdout,r.stdout[-400:]
        verify_mcp(ctl,env,runs[0]['id'])
        tid=json.loads(r.stdout)['threadId']
        again=cmd(t3,'thread','send',tid,'SWARM_DEMO_STATUS','--wait','--json','--base-dir',t3dir)
        assert runs[0]['id'] in again.stdout,again.stdout[-300:]
        assert len(json.loads(cmd(ctl,'list').stdout))==1
        assert len(json.loads(cmd(ctl,'inspect',runs[0]['id']).stdout)['attempts'])==2
        assert not cmd('git','status','--porcelain').stdout.strip()
        print('PASS: T3 local ACP -> Swarm Runtime -> 100 cases -> T3 reply. One run, clean checkout.')
    finally:
        if (root/'methods.txt').exists():print('ACP:',(root/'methods.txt').read_text().splitlines()[:20])
        else:print('Server:',(root/f'log-{t3port}').read_text()[-600:])
