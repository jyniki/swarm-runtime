#!/usr/bin/env python3
"""Local candidate-set coordinator: atomically announce verified results, never publish Git refs."""
import argparse
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
from graphlib import TopologicalSorter


class Blocked(Exception):
    pass


def require(valid, message):
    if not valid:
        raise Blocked(message)


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':'), ensure_ascii=False).encode()


def digest(content):
    return hashlib.sha256(content).hexdigest()


def save(path, data):
    fd, temp = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as out:
            out.write(canonical(data)+b'\n')
            out.flush()
            os.fsync(out.fileno())
        os.replace(temp, path)
        directory = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        Path(temp).unlink(missing_ok=True)


def alias(name):
    return isinstance(name, str) and re.fullmatch('[a-zA-Z0-9][a-zA-Z0-9_.-]{0,95}', name)


def git(repo, *args):
    env = {k:v for k,v in os.environ.items() if not k.startswith('GIT_')}
    env.update(GIT_TERMINAL_PROMPT='0', GIT_NO_LAZY_FETCH='1', GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')
    return subprocess.check_output(['git','-C',str(repo),'-c','core.hooksPath=/dev/null','-c','core.fsmonitor=false',*args],
                                   env=env, timeout=15, stderr=subprocess.PIPE)


def ctl(*args, payload=None):
    cmd = [os.getenv('SWARMCTL','swarmctl'), *args]
    result = subprocess.run(cmd, input=None if payload is None else canonical(payload), capture_output=True, timeout=40)
    require(result.returncode == 0, f'{args[0]} failed: '+result.stderr.decode(errors='replace')[:250])
    return json.loads(result.stdout)


def load(manifest, allowed=()):
    data = json.loads(manifest.read_bytes())
    require(isinstance(data,dict) and set(data)=={'bundle','repositories','contracts'} and alias(data['bundle']), 'invalid bundle manifest')
    repos = data['repositories']
    require(isinstance(repos,dict) and 2<=len(repos)<=32, 'expected 2 to 32 projects')
    graph = {}
    peers = set()
    for project, spec in repos.items():
        require(alias(project) and isinstance(spec,dict) and set(spec)-{'peer'}=={'base','depends','request'}, 'invalid project specification')
        require(re.fullmatch('[a-f0-9]{40}|[a-f0-9]{64}',spec['base']), f'{project}: full SHA required')
        deps = spec['depends']
        require(isinstance(deps,list) and all(k in repos for k in deps) and len(deps)==len(set(deps)), 'invalid dependency')
        graph[project]=deps
        q = spec['request']
        require(isinstance(q,dict) and set(q)<={'goal','acceptance','commander','tasks','checks','context'} and q.get('goal'), 'invalid or unsafe request fields')
        require(isinstance(q.get('checks'),list) and q['checks'] and all(alias(k) for k in q['checks']), 'each project needs checks')
        if 'peer' in spec:
            peer = spec['peer']
            require(alias(peer) and peer not in ('auto','local'), 'invalid peer')
            peers.add(f'{project}={peer}')
            tasks = q.get('tasks')
            require(q.get('commander')=='manual' and isinstance(tasks,list) and tasks,
                    f'{project}: explicit manual plan required for remote writes')
            for t in tasks:
                require(isinstance(t,dict) and set(t)<={'id','goal','write','action','acceptance'}
                        and alias(t.get('id')) and alias(t.get('action')) and t['action']!='jcode'
                        and isinstance(t.get('write'),list) and t['write'],
                        f'{project}: expected independent fixed write actions without node overrides')
            require(len({t['id'] for t in tasks})==len(tasks), 'duplicate remote task')
    require(sorted(peers)==sorted(allowed), 'remote scope mismatch; require exact --allow-peer PROJECT=NODE')
    order = tuple(TopologicalSorter(graph).static_order())
    require(isinstance(data['contracts'],list) and data['contracts'], 'at least one cross-project contract is required')
    for group in data['contracts']:
        require(isinstance(group,dict) and len(group)>=2 and group.keys()<=repos.keys(), 'invalid contract group')
        for rel in group.values():
            require(re.fullmatch(r'[a-zA-Z0-9_./-]+',rel) and not rel.startswith('/') and not set(rel.split('/'))&{'.','..','.git',''},'invalid contract path')
    return data, order


def preflight(data):
    registered = ctl('project','list')
    identities={}
    for name,spec in data['repositories'].items():
        require(name in registered, f'{name}: project must be explicitly registered')
        info=ctl('project','resolve',name)
        repo=Path(info['root']).resolve(strict=True)
        base=spec['base']
        require(git(repo,'rev-parse','--verify',base+'^{commit}').decode().strip()==base, f'{name}: unverifiable baseline')
        common=git(repo,'rev-parse','--path-format=absolute','--git-common-dir').decode().strip()
        identities[name]={'root':str(repo),'origin':info.get('origin',''),'git_dir':str(Path(common).resolve())}
        if 'peer' in spec:
            peer = spec['peer']
            check = ctl('nodes','check',peer,name,'--base',base,'--write')
            require(check['candidate_push'] and check['base']==base and check['origin']==info['origin']
                    and check['instance'], f'{name}: peer identity or write channel mismatch')
            identities[name].update(peer=peer, instance=check['instance'])
    require(len(set(v['git_dir'] for v in identities.values()))==len(identities),'duplicate repository checkout')
    return identities


def candidate(run,name,spec):
    base = spec['base']
    latest=next((a for a in reversed(run['attempts']) if a['revision']==run['revision'] and a['task']=='@integration' and a['status']!='superseded'),None)
    require(latest and latest['status']=='done' and latest['result'].get('passed'),f'{name}: no successful integration')
    result=latest['result']
    repo=Path(run['delivery']).resolve(strict=True)
    require(str(repo)==str(Path(result['path']).resolve(strict=True)),f'{name}: delivery path changed')
    require(git(repo,'rev-parse','HEAD').decode().strip()==base,f'{name}: HEAD drifted')
    require(Path(git(repo,'rev-parse','--path-format=absolute','--git-common-dir').decode().strip()).resolve()==
            Path(git(run['path'],'rev-parse','--path-format=absolute','--git-common-dir').decode().strip()).resolve(),f'{name}: foreign worktree')
    require(not git(repo,'diff','--no-ext-diff','--name-only','--') and not git(repo,'ls-files','--others','--exclude-standard'),
            f'{name}: unverified worktree edits')
    patch=git(repo,'diff','--no-ext-diff','--no-textconv','--no-renames','--cached','--binary','--full-index',base,'--')
    sha=digest(patch)
    require((sha if patch else '')==result.get('sha256',''),f'{name}: staged candidate changed')
    if patch:
        require(digest(Path(result['patch']).read_bytes())==sha,f'{name}: altered integration artifact')
    proof = {'project':name,'run_id':run['id'],'base':base,'integration_id':latest['id'],'revision':run['revision'],
            'worktree':str(repo),'patch_sha256':sha,'checks':run['request']['checks'],'files':result.get('files',[])}

    if 'peer' in spec:
        workers = [a for a in run['attempts'] if a['kind']=='worker' and a['revision']==run['revision']
                   and a['status']=='done']
        require(sorted(a['task'] for a in workers)==sorted(t['id'] for t in spec['request']['tasks']),
                f'{name}: remote attempts missing or repeated')
        proof['peer'] = spec['peer']
        proof['receipts'] = []
        for a in workers:
            res = a['result']
            commit = res.get('commit','')
            require(a['node']==spec['peer'] and res.get('passed') and
                    res.get('git_ref')=='refs/swarm/candidates/'+a['id'] and
                    re.fullmatch('[0-9a-f]{40}|[0-9a-f]{64}',commit) and
                    git(repo,'rev-list','--parents','-1',commit).decode().split()==[commit,base],
                    f'{name}: invalid remote receipt')
            proof['receipts'].append(dict(task=a['task'],attempt=a['id'],commit=commit,ref=res['git_ref']))
    return proof


def contracts(data,candidates):
    result=[]
    for group in data['contracts']:
        hashes=set()
        for name,path in group.items():
            repo=candidates[name]['worktree']
            mode=git(repo,'ls-files','--stage','--',path).split(b' ',1)[0]
            require(mode in (b'100644',b'100755'),f'{name}: contract must be a tracked regular file')
            hashes.add(digest(git(repo,'show',':'+path)))
        require(len(hashes)==1,'cross-repository contract mismatch')
        result.append(dict(paths=group,sha256=hashes.pop()))
    return result


def coordinate(data,order,folder,verify_only,timeout):
    journal=folder/'journal.json'
    output=folder/'delivery.json'
    fingerprint=digest(canonical(data))
    if journal.exists():
        log=json.loads(journal.read_text())
        require(log['manifest_sha256']==fingerprint,'changed manifest; use a new bundle id')
        require(log['identities']==preflight(data),'project mapping changed')
    else:
        require(not verify_only, 'no journal to verify')
        log={'manifest_sha256':fingerprint,'runs':{},'identities':preflight(data),'state':'active'}
        save(journal,log)
    if verify_only:
        require(output.is_file() and log['state']=='ready','bundle has not been released')
    deadline=time.monotonic()+timeout
    while True:
        ready={};pending={}
        for name in order:
            spec=data['repositories'][name]
            if not all(d in ready for d in spec['depends']):
                pending[name]='dependencies'
                continue
            ref=f"{data['bundle']}:{name}"
            if name not in log['runs']:
                require(not verify_only and log['state']!='ready','missing known run')
                if 'peer' in spec:
                    require(log['identities'][name]==preflight({'repositories': {name: spec}})[name],
                            f'{name}: peer changed before dispatch')
                q=dict(spec['request'],project=name,base=spec['base'],mode='local',source='bundle',reference=ref)
                if 'peer' in spec:
                    q.update(mode='remote', tasks=[dict(t,node=spec['peer']) for t in q['tasks']])
                # Keep the original serialized request stable if the submit reply is lost.
                run=ctl('submit','-','--key',f'bundle:{fingerprint}:{name}',payload=q)
                log['runs'][name]=run['id'];save(journal,log)
            else:
                run=ctl('inspect',log['runs'][name])
            req=run['request'];identity=log['identities'][name]
            require((req['project'],req['base'],req['source'],req['reference'],run['path'],run.get('origin',''))==
                    (name,spec['base'],'bundle',ref,identity['root'],identity['origin']),f'{name}: run mismatch')
            require(req['mode']==('remote' if 'peer' in spec else 'local'), f'{name}: execution mode changed')
            require(set(spec['request']['checks'])<=set(req['checks']),f'{name}: missing checks')
            state=run['state']
            require(state not in ('blocked','cancelled','cancelling'),f'{name}: {state}')
            if state!='ready':
                pending[name]=state
                continue
            ready[name]=candidate(run,name,spec)
            if name in log.get('accepted',{}):
                require(log['accepted'][name]==ready[name],f'{name}: accepted candidate drift')
            else:
                require(not verify_only,'unknown approved candidate')
                log.setdefault('accepted',{})[name]=ready[name];save(journal,log)
        if not pending:
            require(log['identities']==preflight(data), 'project or peer changed before release')
            result=dict(bundle=data['bundle'],manifest_sha256=fingerprint,candidates=ready,contracts=contracts(data,ready))
            instances = {k: identity['instance'] for k,identity in log['identities'].items() if 'peer' in identity}
            if instances:
                result['peer_instances'] = instances
            # Recheck the entire set after cross-repo comparisons. Earlier
            # candidates may have been revised during a long verification.
            for name, proof in ready.items():
                current = ctl('inspect',proof['run_id'])
                require(current['state']=='ready' and current['request']['base']==proof['base']
                        and current['request']['project']==name and current['path']==log['identities'][name]['root']
                        and candidate(current,name,data['repositories'][name])==proof,
                        f'{name}: candidate changed during verification')
            result['set_sha256']=digest(canonical(result))
            if verify_only or output.exists():
                require(json.loads(output.read_text())==result,'delivery manifest changed')
            else:
                save(output,result)
            if not verify_only:
                log['state']='ready';save(journal,log)
            return dict(status='verified' if verify_only else 'ready',delivery=str(output),sha256=result['set_sha256']),0
        require(not verify_only and log['state']!='ready','approved candidate is no longer ready')
        if time.monotonic()>=deadline or all(state in ('dependencies','awaiting_review','paused','choosing') for state in pending.values()):
            return dict(status='pending',pending=pending,runs=log['runs']),2
        time.sleep(.3)


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('manifest',type=Path)
    parser.add_argument('--allow-peer', action='append', default=[], metavar='PROJECT=NODE')
    parser.add_argument('--verify',action='store_true')
    parser.add_argument('--wait',type=int,default=30,help='polling deadline (seconds)')
    args=parser.parse_args()
    os.umask(0o077)
    data,order=load(args.manifest,args.allow_peer)
    folder=Path(os.environ.get('SWARM_HOME','~/.local/share/swarm')).expanduser().resolve()/'bundles'/data['bundle']
    folder.mkdir(parents=True,exist_ok=True)
    with (folder/'bundle.lock').open('a') as lock:
        fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
        result,code=coordinate(data,order,folder,args.verify,args.wait)
    print(json.dumps(result,ensure_ascii=False));return code


if __name__=='__main__':
    try:
        sys.exit(main())
    except (Blocked,KeyError,ValueError,TypeError,OSError,subprocess.SubprocessError) as err:
        print(json.dumps(dict(status='blocked',reason=str(err)[:300]),ensure_ascii=False));sys.exit(1)
