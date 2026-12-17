#!/usr/bin/env python3
"""Two isolated Go peers and a private Git candidate source, no network or credentials."""
import json
import os
from pathlib import Path
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import time


def main():
    binary=Path(sys.argv[1] if len(sys.argv)>1 else 'bin/swarmctl').resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix='swarm-channel-') as tmp:
        d=Path(tmp).resolve()
        env=dict(PATH=str(d)+':/usr/bin:/bin', HOME=tmp,GIT_CONFIG_NOSYSTEM='1',GIT_CONFIG_GLOBAL='/dev/null',GIT_AUTHOR_DATE='2020-01-01T00:00:00Z',GIT_COMMITTER_DATE='2020-01-01T00:00:00Z')
        with socket.socket() as sock:
            sock.bind(('127.0.0.1',0));env['SWARM_ADDR']='127.0.0.1:'+str(sock.getsockname()[1])
        def cli(*args,data=None,ok=True):
            p=subprocess.run([binary,*args],input=data,cwd=d,env=env,text=True,capture_output=True,timeout=40)
            if ok and p.returncode:raise RuntimeError(p.stderr)
            return json.loads(p.stdout) if p.stdout.strip() and args[0]!='init' else None
        def git(root,*args):
            return subprocess.check_output(['git','-C',root,'-c','core.hooksPath=/dev/null','-c','user.name=Demo','-c','user.email=demo@example.invalid',*args],env=env,text=True).strip()
        hub=d/'hub.git';git(d,'init','--bare','-q',str(hub))
        local=d/'coordinator';remote=d/'peer'
        for root in [remote,local]:
            root.mkdir();env['SWARM_HOME']=str(root/'state');src=root/'demo';src.mkdir()
            git(src,'init','-q');git(src,'remote','add','origin','https://example.invalid/demo');git(src,'remote','add','hub',str(hub))
            (src/'seed').write_text('baseline\n');git(src,'add','seed');git(src,'commit','-qm','base')
            cli('init','--project',str(src));cf=root/'state/config.json';cfg=json.loads(cf.read_text())
            cfg.update(workspace='git',worktrees=str(root/'trees'),roots=[],actions={'write':['sh','-c','printf demo > result']})
            if root==remote:cfg['candidate_push_remote']={'demo':'hub'}
            else:
                cfg['nodes']={'peer':dict(host='isolated-peer',binary='/local/swarmctl',projects=['demo'],slots=1,candidate_fetch_remote={'demo':'hub'})}
                cfg.update(require_checks=True,checks={'verify':['sh','-c','test "$(cat result)" = demo']})
            cf.write_text(json.dumps(cfg))
        assert git(local/'demo','rev-parse','HEAD')==git(remote/'demo','rev-parse','HEAD')
        # Replace only the child process's SSH transport, never the actual node or Git protocol.
        shim=d/'ssh';shim.write_text('#!'+sys.executable+'\n'+'''import sys,os
if sys.argv[-3:]!=['isolated-peer','/local/swarmctl','node-exec']:raise SystemExit(1)
os.environ['SWARM_HOME']='''+repr(str(remote/'state'))+'''\nos.execv('''+repr(str(binary))+''',['swarmctl','node-exec'])\n''');shim.chmod(0o700)
        p=subprocess.Popen([binary,'serve'],env=env,cwd=d)
        try:
            for _ in range(70):
                if cli('health',ok=False):break
                time.sleep(.1)
            plan=dict(project='demo',goal='one remote candidate',mode='remote',commander='manual',tasks=[dict(id='part',action='write',node='peer',write=['result'],goal='create result')],checks=['verify'])
            rid=cli('submit','-','--key','demo-channel',data=json.dumps(plan))['id'];r=cli('wait',rid,'25',ok=False)
            assert r['state']=='awaiting_review',r.get('reason');assert (Path(r['delivery'])/'result').read_text()=='demo'
            a=r['attempts'][0];ref=a['result']['git_ref'];assert ref=='refs/swarm/candidates/'+a['id'] and a['result']['commit']==git(hub,'rev-parse',ref)
            for root in [local,remote]:assert not git(root/'demo','status','--porcelain')
            assert len(git(hub,'for-each-ref','--format=%(refname)').splitlines())==1
            print('PASS: local transport, separate repos/states, one candidate ref, verified delivery, both source trees clean')
        finally:p.terminate();p.wait(timeout=20)

if __name__=='__main__':main()
