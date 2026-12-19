#!/usr/bin/env python3
"""Run SW-019 against three synthetic repositories and an isolated coordinator."""
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time
from fixture import binary

SCRIPT=Path(__file__).resolve().with_name('bundle.py')


def exercise(root,ctl,peer=None):
    state=root/'state'
    with socket.socket() as temp:
        temp.bind(('127.0.0.1',0));port=temp.getsockname()[1]
    env=dict(HOME=str(root),PATH=os.environ['PATH'],SWARMCTL=ctl,SWARM_HOME=str(state),
             SWARM_ADDR=f'127.0.0.1:{port}',GIT_CONFIG_NOSYSTEM='1',GIT_CONFIG_GLOBAL='/dev/null')

    if peer and os.getenv('SSH_AUTH_SOCK'):
        env['SSH_AUTH_SOCK'] = os.environ['SSH_AUTH_SOCK']
    env.update(GIT_AUTHOR_DATE='2020-01-01T00:00:00Z', GIT_COMMITTER_DATE='2020-01-01T00:00:00Z')

    def command(*args,cwd=root):
        return subprocess.check_output(args,cwd=cwd,env=env,text=True,timeout=20).strip()

    command(ctl,'init')
    cf=state/'config.json'
    cfg=json.loads(cf.read_text())
    cfg.update(workspace='git',worktrees=str(root/'trees'),require_checks=True,roots=[],
               actions={'produce':['sh','-c','echo v2 > schema.txt'],
                        'conflict':['sh','-c','echo v3 > schema.txt'],
                        'fail':['false']},checks={'verify':['grep','^v[23]$','schema.txt']})
    repos={}
    for name in ('contracts','api','client'):
        p=root/name;p.mkdir()
        def git(*args):return command('git','-c','core.hooksPath=/dev/null',*args,cwd=p)
        git('init','-q');(p/'schema.txt').write_text('v1\n');(p/'repo').write_text(name)
        git('add','--','repo','schema.txt');git('-c','user.name=demo','-c','user.email=demo@example.invalid',
                                              '-c','commit.gpgsign=false','commit','-qm','baseline')
        cfg['projects'][name]=str(p)
        task=dict(id='edit',action='produce',goal='update fixture schema',write=['schema.txt'])
        repos[name]=dict(base=git('rev-parse','HEAD'),depends=[] if name=='contracts' else ['contracts'],
                         request=dict(goal='demo',commander='manual',tasks=[task],checks=['verify']))
    if peer:
        host, remote, base = peer
        assert base == repos['api']['base']
        command('git','remote','add','origin','https://example.invalid/swarm/api.git',cwd=root/'api')
        command('git','remote','add','hub',host+':'+remote+'/hub.git',cwd=root/'api')
        cfg.update(nodes={'peer':dict(host=host,binary=remote+'/node',projects=['api'],slots=1,
                                     candidate_fetch_remote={'api':'hub'})})
        cfg['actions']['peerwrite']=['false']
        repos['api']['peer']='peer'
        repos['api']['request']['tasks'][0]['action']='peerwrite'
    cf.write_text(json.dumps(cfg))
    spec=dict(bundle='example',repositories=repos,contracts=[{k:'schema.txt' for k in repos}]);f=root/'manifest.json'

    def bundle(expected,*args,doc=spec,allow=bool(peer)):
        f.write_text(json.dumps(doc))
        options=['--allow-peer','api=peer'] if allow else []
        r=subprocess.run([sys.executable,'-B',SCRIPT,f,*options,*args],cwd=root,env=env,text=True,capture_output=True,timeout=40)
        assert r.returncode==expected,(r.stdout,r.stderr)
        data=json.loads(r.stdout)
        assert data['status']==('blocked' if expected==1 else 'pending' if expected==2 else 'verified' if args else 'ready'),data
        return data

    def approve(data,*names):
        for name in names:
            rid=data['runs'][name]
            row=json.loads(command(ctl,'inspect',rid))
            assert row['state']=='awaiting_review',row['state']
            candidate=Path(row['delivery'])/'schema.txt'
            assert candidate.read_text() in ('v2\n','v3\n')
            command(ctl,'approve',rid,'verified synthetic fixture')

    def start():
        p=subprocess.Popen([ctl,'serve'],env=env,cwd=root)
        for _ in range(100):
            try:
                with socket.create_connection(('127.0.0.1',port),.1):return p
            except OSError:time.sleep(.1)
        p.terminate();p.wait(timeout=8);raise RuntimeError('server not ready')

    def journal(name):return state/'bundles'/name/'journal.json'
    proc=start()
    try:
        cycle=json.loads(json.dumps(spec));cycle['repositories']['contracts']['depends']=['api']
        bundle(1,doc=cycle)
        bad=json.loads(json.dumps(spec));bad['repositories']['api']['base']='0'*40
        bundle(1,doc=bad);assert json.loads(command(ctl,'list'))==[]
        denied=json.loads(json.dumps(spec));denied['repositories']['api']['peer']='other'
        assert 'remote scope mismatch' in bundle(1,doc=denied)['reason']
        denied['repositories']['api']['peer']='peer'
        assert 'remote scope mismatch' in bundle(1,doc=denied,allow=False)['reason']
        denied['repositories']['api']['request']['tasks'][0]['node']='local'
        assert 'node overrides' in bundle(1,doc=denied,allow=True)['reason']
        if peer:
            command('git','remote','set-url','origin','https://example.invalid/other.git',cwd=root/'api')
            assert 'nodes failed' in bundle(1)['reason']
            command('git','remote','set-url','origin','https://example.invalid/swarm/api.git',cwd=root/'api')
        assert json.loads(command(ctl,'list'))==[]
        pending=bundle(2);assert set(pending['runs'])=={'contracts'}
        # Recreate a journal with a receipt lost after the server committed it.
        j=journal('example');log=json.loads(j.read_text());log['runs']={};j.write_text(json.dumps(log))
        proc.terminate();proc.wait(timeout=15);proc=start()
        assert bundle(2)['runs']==pending['runs']
        approve(pending,'contracts');remaining=bundle(2)
        assert set(remaining['pending'])=={'api','client'}
        approve(remaining,'api','client');ready=bundle(0)
        receipt=Path(ready['delivery']);original=receipt.read_text()
        assert bundle(0,'--verify')['sha256']==ready['sha256']==bundle(0)['sha256']
        assert len(json.loads(command(ctl,'list')))==3
        if peer:
            assert set(json.loads(original)['peer_instances'])=={'api'}
            saved=journal('example').read_text()
            stale=json.loads(saved);stale['identities']['api']['instance']='0'*24
            journal('example').write_text(json.dumps(stale))
            assert 'project mapping changed' in bundle(1,'--verify')['reason']
            journal('example').write_text(saved)
            assert len(json.loads(command(ctl,'list')))==3
        receipt.write_text('{}');bundle(1,'--verify');receipt.write_text(original)
        edit=json.loads(json.dumps(spec));edit['repositories']['client']['request']['goal']='different'
        bundle(1,doc=edit)
        api_dir=Path(json.loads(original)['candidates']['api']['worktree'])
        (api_dir/'schema.txt').write_text('drift')
        bundle(1,'--verify');bundle(1)
        conflict=json.loads(json.dumps(spec));conflict['bundle']='mismatch'
        conflict['repositories']['client']['request']['tasks'][0]['action']='conflict'
        approve(bundle(2,doc=conflict),'contracts');approve(bundle(2,doc=conflict),'api','client')
        assert 'contract mismatch' in bundle(1,doc=conflict)['reason']
        assert not (journal('mismatch').parent/'delivery.json').exists()
        failed=json.loads(json.dumps(spec));failed['bundle']='failed';failed['repositories']['contracts']['request']['tasks'][0]['action']='fail'
        assert 'blocked' in bundle(1,doc=failed)['reason']
        assert set(json.loads(journal('failed').read_text())['runs'])=={'contracts'}
        assert not (journal('failed').parent/'delivery.json').exists()
        for p in cfg['projects'].values():assert command('git','status','--porcelain',cwd=p)==''
        if peer:
            proof=json.loads(original)['candidates']['api']
            assert proof['peer']=='peer' and len(proof['receipts'])==1
            return dict(sha256=ready['sha256'],runs=remaining['runs'],api=proof['receipts'][0],
                        recovered=True,instance_drift_rejected=True,wrong_origin_rejected=True,drift_rejected=True,
                        contract_mismatch_rejected=True,failed_dependency_rejected=True,clean=True)
        print('PASS: 3-repo bundle, DAG, restart, missing receipt dedup, candidate hashes, contract mismatch, drift and fail-closed')
    finally:
        proc.terminate();proc.wait(timeout=15)


if __name__=='__main__':
    exe=binary(sys.argv[1] if len(sys.argv)>1 else None)
    with tempfile.TemporaryDirectory(prefix='bundle-') as tmp:
        exercise(Path(tmp).resolve(),str(exe))
