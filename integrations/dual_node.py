#!/usr/bin/env python3
"""SW-012: opt-in synthetic SSH parity, wrong SHA and lost-receipt exercise."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time

# Run identical source on each host. Nothing in the generated Git project is
# cloned, relayed or published; the URL is an offline identity label only.
BASELINE = r'''
import pathlib, os, subprocess
from pathlib import Path
repo = root/'demo'
repo.mkdir()
def git(*args):
    env = dict(PATH='/usr/bin:/bin', HOME=str(root), GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1',
               GIT_AUTHOR_DATE='2020-01-01T00:00:00Z', GIT_COMMITTER_DATE='2020-01-01T00:00:00Z')
    return subprocess.check_output(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgsign=false',
        '-c', 'user.name=Fixture','-c','user.email=test@example.invalid',*args],
        cwd=repo, env=env, text=True).strip()
git('init','-q')
git('remote','add','origin','https://example.invalid/swarm/demo.git')
(repo/'README').write_text('SWARM-DEMO-PARITY\n')
git('add','README');git('commit','-qm','synthetic baseline');sha=git('rev-parse','HEAD')
'''

# A remote fixed action records its own invocation outside the checkout. The
# count is independent of the coordinator's view of duplicate attempts.
IDENTIFY = r'''
import subprocess,sys
from pathlib import Path
if Path('README').read_text()!='SWARM-DEMO-PARITY\n':raise SystemExit(2)
head=subprocess.check_output(['git','rev-parse','HEAD'], text=True).strip()
with (Path(__file__).parent/'invocations').open('a') as log:print(head,file=log)
print(head)
'''

NODE_WRAPPER = r'''#!/usr/bin/env python3
import json, os, pathlib, subprocess, sys, time
base=pathlib.Path(__file__).resolve().parent
raw=sys.stdin.buffer.read()
job=json.loads(raw)
op=sys.argv[1]
env=dict(HOME=str(base),SWARM_HOME=str(base),PATH='/usr/bin:/bin')
reply=subprocess.check_output([sys.executable,'-I','-B',base/'worker.py',op],input=raw,env=env,cwd=base)
if op=='node-exec' and job['Task']['id']=='lost':
    if not (base/'node-jobs'/job['ID']/'receipt.json').is_file():raise SystemExit(99)
    print('SWARM_SYNTHETIC_RECEIPT_DURABLE',flush=True)
    time.sleep(.5)
else:
    sys.stdout.buffer.write(reply)
'''

# Only our child SSH transport is terminated. Do not reuse or affect an SSH
# control master, running service, firewall, or host connection configuration.
SSH_SHIM = r'''#!/usr/bin/env python3
import os, subprocess, sys
from pathlib import Path
args=[REAL_SSH,'-S','none','-o','ControlMaster=no',*sys.argv[1:]]
if args[-1]!='node-exec':os.execv(args[0],args)
proc=subprocess.Popen(args,stdin=sys.stdin,stdout=subprocess.PIPE)
try:
    line=proc.stdout.readline()
    if line==b'SWARM_SYNTHETIC_RECEIPT_DURABLE\n':
        proc.kill();proc.wait(timeout=5)
        (Path(__file__).parent/'interrupted').touch(exist_ok=False)
        sys.exit(255)
    sys.stdout.buffer.write(line+proc.stdout.read())
    sys.exit(proc.wait(timeout=5))
finally:
    if proc.poll() is None:proc.kill();proc.wait(timeout=5)
'''


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--host',required=True,help='Existing, verified SSH alias; no configuration is changed')
    parser.add_argument('--bin',type=Path,default=Path('bin/swarmctl'))
    args=parser.parse_args()
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,63}',args.host):
        parser.error('Expected a single SSH alias')
    exe=args.bin.resolve(strict=True)
    ssh=shutil.which('ssh')
    if not ssh:raise RuntimeError('missing ssh')
    tag=secrets.token_hex(16)
    remote='/tmp/swarm-dual-'+tag
    header=f'from pathlib import Path\nroot=Path({remote!r})\n'
    ssh_args=[ssh,'-T','-S','none','-o','ControlMaster=no','-o','BatchMode=yes','-o',
              'ClearAllForwardings=yes','-o','StrictHostKeyChecking=yes','-o','ConnectTimeout=7',
              args.host,'python3 -I -B -']

    def remote_script(source):
        return subprocess.check_output(ssh_args,input=header+source,text=True,timeout=25).strip()

    installed=False
    worker=(Path(__file__).resolve().parents[1]/'deploy/swarm-node.py').read_text()
    evidence={}
    try:
        remote_script("root.mkdir(mode=0o700)\n(root/'marker').write_text(root.name)\n")
        installed=True
        setup=f'WORKER={worker!r}\nWRAPPER={NODE_WRAPPER!r}\nACTION={IDENTIFY!r}\n'
        result=json.loads(remote_script(setup+BASELINE+'''
import hashlib,json,sys
(root/'worker.py').write_text(WORKER)
(root/'node').write_text(WRAPPER);(root/'node').chmod(0o700)
(root/'identify.py').write_text(ACTION)
(root/'node.json').write_text(json.dumps(dict(format='swarm/2',projects={'demo':str(repo)},
    actions={'identify':[sys.executable,'-I','-B',str(root/'identify.py')]})))
print(json.dumps(dict(sha=sha,worker=hashlib.sha256((root/'worker.py').read_bytes()).hexdigest())))
'''))
        assert result['worker']==hashlib.sha256(worker.encode()).hexdigest()
        with tempfile.TemporaryDirectory(prefix='swarm-dual-') as tmp:
            root=Path(tmp).resolve()
            generated={'root':root}
            exec(BASELINE,generated)
            git=generated['git'];repo=generated['repo'];sha=generated['sha']
            assert sha==result['sha'], 'independently generated baseline mismatch'
            evidence['baseline_sha']=sha
            shim=root/'ssh'
            shim.write_text(SSH_SHIM.replace('REAL_SSH',repr(ssh)))
            shim.chmod(0o700)
            state=root/'state'
            with socket.socket() as s:
                s.bind(('127.0.0.1',0));port=s.getsockname()[1]
            env=dict(PATH=str(root)+':'+os.environ['PATH'],HOME=str(root),SWARM_HOME=str(state),
                     SWARM_ADDR='127.0.0.1:'+str(port),GIT_CONFIG_NOSYSTEM='1',GIT_CONFIG_GLOBAL='/dev/null')
            if os.getenv('SSH_AUTH_SOCK'):env['SSH_AUTH_SOCK']=os.environ['SSH_AUTH_SOCK']

            def cli(*argv, body=None, expect=0):
                p=subprocess.run([exe,*argv],env=env,cwd=repo,input=body,text=True,
                                 capture_output=True,timeout=55)
                if p.returncode!=expect:raise RuntimeError((argv[0],p.returncode,p.stderr[-260:]))
                if argv[0]=='init' or not p.stdout:return None
                return json.loads(p.stdout)

            def submit(key,*items):
                tasks=[dict(id=k,node=n,action='identify',goal='report checked revision') for k,n in items]
                job=dict(project='demo',commander='manual',mode='hybrid',tasks=tasks,goal='synthetic parity')
                return cli('submit','-','--key',key,body=json.dumps(job))['id']

            cli('init','--project',str(repo))
            config=state/'config.json';c=json.loads(config.read_text())
            c.update(nodes={'peer':dict(host=args.host,binary=remote+'/node',projects=['demo'],slots=1)},
                     actions={'identify':['git','rev-parse','HEAD']},roots=[],workspace='git',
                     checks={'verify':['git','diff','--exit-code','HEAD']},require_checks=True,
                     project_checks={'demo':['verify']},worktrees=str(root/'trees'),timeout_seconds=35)
            config.write_text(json.dumps(c))
            proc=subprocess.Popen([exe,'serve'],env=env,cwd=root)
            try:
                for _ in range(100):
                    if proc.poll() is not None:raise RuntimeError('coordinator exited')
                    try:
                        with socket.create_connection(('127.0.0.1',port),.2):break
                    except OSError:time.sleep(.1)
                else:raise TimeoutError('coordinator not ready')
                health=cli('nodes','check','peer','demo','--base',sha)
                assert health['engine']=='python-readonly' and health['base']==sha and health['os']=='linux'
                evidence['preflight']='read-only project and baseline matched'
                share=submit('parity',('local','local'),('peer','peer'))
                r=cli('wait',share,'45')
                assert r['state']=='awaiting_review'
                assert {(a['node'],a['result']['text']) for a in r['attempts'] if a['kind']=='worker'}=={
                    ('local',sha),('peer',sha)}
                evidence['parity']='matched'
                lost=submit('lost',('lost','peer'))
                r=cli('wait',lost,'45',expect=1)
                assert r['state']=='blocked' and (root/'interrupted').is_file()
                assert len(r['attempts'])==1 and r['attempts'][0]['status']=='unknown'
                attempt=r['attempts'][0]['id']
                assert submit('lost',('lost','peer'))==lost
                cli('retry',lost,'lost',expect=1)
                cli('recover',lost,attempt)
                r=cli('wait',lost,'45')
                assert r['state']=='awaiting_review'
                records=[a for a in r['attempts'] if a['kind']=='worker']
                assert len(records)==1 and records[0]['id']==attempt and records[0]['result']['text']==sha
                evidence['lost_receipt']='blocked, duplicate suppressed, original attempt recovered'
                (repo/'local-only').write_text('revision only on coordinator\n')
                git('add','local-only');git('commit','-qm','negative test')
                assert git('rev-parse','HEAD')!=sha
                bad=submit('mismatch',('mismatch','peer'))
                r=cli('wait',bad,'45',expect=1)
                assert r['state']=='blocked' and len(r['attempts'])==1
                assert r['attempts'][0]['status']=='failed' and 'git' in r['attempts'][0]['error']
                assert not git('status','--porcelain')
                evidence['unknown_sha']='rejected before worker action'
                counts=json.loads(remote_script('''
import json
jobs=list((root/'node-jobs').iterdir())
print(json.dumps(dict(calls=(root/'invocations').read_text().splitlines(),
                      checkouts=sum((x/'checkout').exists() for x in jobs),
                      receipts=sum((x/'receipt.json').is_file() for x in jobs))))
'''))
                assert counts=={'calls':[sha,sha],'checkouts':0,'receipts':2},counts
                evidence.update(remote_action_count=len(counts['calls']),receipts=counts['receipts'])
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    try:proc.wait(timeout=10)
                    except subprocess.TimeoutExpired:proc.kill();proc.wait(timeout=5)
        evidence['local_cleanup']=not root.exists()
    finally:
        if installed:
            cleaned=remote_script('''
import re,shutil
if root.parent!=Path('/tmp') or not re.fullmatch('swarm-dual-[0-9a-f]{32}',root.name):raise SystemExit(3)
if root.is_symlink() or (root/'marker').read_text()!=root.name:raise SystemExit(4)
shutil.rmtree(root)
print(not root.exists())
''')
            if cleaned!='True':raise RuntimeError('remote cleanup not verified: '+remote)
            evidence['remote_cleanup']=True
    print(json.dumps(evidence,sort_keys=True,indent=2))


if __name__=='__main__':
    main()
