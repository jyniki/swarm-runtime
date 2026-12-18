#!/usr/bin/env python3
"""Scale the actual scheduler and Git execution path without invoking models."""
from pathlib import Path
import hashlib,json,sys,subprocess,tempfile,socket,time
from fixture import binary, fixture_env
exe=binary(sys.argv[1] if len(sys.argv)>1 else None)
results=[]
for size in (2,4,8,16,32):
    with tempfile.TemporaryDirectory(prefix='swarm-bench-') as tmp:
        d=Path(tmp).resolve();repo=d/'sample';repo.mkdir()
        with socket.socket() as sock:
            sock.bind(('127.0.0.1',0));port=sock.getsockname()[1]
        env=fixture_env(d,d/'data',port)
        def cmd(*args,stdin=None):return subprocess.check_output(args,env=env,cwd=repo,text=True,input=stdin,timeout=90)
        cmd('git','init','-q');(repo/'seed').write_text('baseline')
        cmd('git','add','seed');cmd('git','-c','core.hooksPath=/dev/null','-c','commit.gpgsign=false','-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','-qm','test')
        cmd(exe,'init','--project',repo);cf=d/'data/config.json';c=json.loads(cf.read_text());c.update(roots=[],workspace='git',parallel=size,write_slots=size,worktrees=str(d/'trees'));ts=[]
        for i in range(size):
            f=f'worker{i}'
            c['actions'][f]=['sh','-c',f'test ! -e worker0 && sleep 0.3 && printf {i} > {f}']
            ts.append(dict(id=f,action=f,goal='isolated write',write=[f]))
        cf.write_text(json.dumps(c));p=subprocess.Popen([exe,'serve'],env=env,cwd=repo)
        try:
            for _ in range(100):
                try:
                    with socket.create_connection(('127.0.0.1',port),timeout=.2):break
                except OSError:time.sleep(.1)
            t=time.monotonic();rid=json.loads(cmd(exe,'submit','-',stdin=json.dumps(dict(goal='isolation',project='sample',commander='manual',mode='local',tasks=ts))))['id']
            waited=subprocess.run([exe,'wait',rid,'80'],env=env,cwd=repo,text=True,capture_output=True,timeout=90)
            duration=time.monotonic()-t
            if waited.returncode:
                row=json.loads(waited.stdout or '{}')
                reason=(row.get('reason') or waited.stderr).strip().replace(str(d),'<fixture>')
                print(json.dumps(dict(tasks=size,run_id=rid,state=row.get('state','unknown'),
                                     reason=reason[:500],wall_seconds=round(duration,3),
                                     binary_sha256=hashlib.sha256(exe.read_bytes()).hexdigest())),
                      file=sys.stderr,flush=True)
                raise SystemExit(waited.returncode)
            r=json.loads(waited.stdout)
            assert r['state']=='awaiting_review' and len(r['attempts'])==size+1
            assert all(Path(r['delivery'],f'worker{i}').read_text()==str(i) for i in range(size))
            assert not cmd('git','status','--porcelain')
            points=sorted((a[field],delta) for a in r['attempts'] if a['kind']=='worker' for field,delta in [('started',1),('ended',-1)])
            n=peak=0
            for _,delta in points:n+=delta;peak=max(peak,n)
            results.append(dict(tasks=size,peak_attempts=peak,wall_seconds=round(duration,3),all_outputs_verified=True));print(results[-1],file=sys.stderr,flush=True)
        finally:p.terminate();p.wait(timeout=15)
print(json.dumps(results,indent=2))
