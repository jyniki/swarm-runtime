#!/usr/bin/env python3
"""Bridge existing workbench records to a Swarm run. No workbench writes."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess


def invoke(*args):
    result = subprocess.run(args, check=True, capture_output=True, text=True, timeout=40)
    return json.loads(result.stdout)


def resolve(source, environment, ref):
    if not ref or ref.startswith('-'):
        raise ValueError('expected an exact workspace, thread or issue ID')
    if source == 'orca':
        repos = invoke('orca', 'repo', 'list', '--environment', environment, '--json')['result']['repos']
        matches = [r for r in repos if r['id'] == ref or r['displayName'] == ref]
        if len(matches) != 1:
            raise ValueError('use one unique repo id')
        obj = matches[0]
        return obj['id'], obj['displayName'], obj['kind']
    if source == 't3':
        args = ['t3', 'thread', 'show', ref, '--messages', '0', '--json']
        if environment != 'local':
            args.extend(['--base-dir', str(Path(environment).expanduser().resolve(strict=True))])
        data = invoke(*args)
        obj = data.get('thread',data)
        return obj.get('threadId') or obj.get('id') or ref, obj.get('projectId'), 'thread'
    args = ['multica','issue','get',ref,'--output','json']
    if environment != 'local':
        args.extend(['--workspace-id',environment])
    obj = invoke(*args)
    obj = obj.get('issue',obj)
    return obj.get('id') or ref, obj.get('project_id') or obj.get('projectId'), 'issue'


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('source',choices=['orca','t3','multica'])
    p.add_argument('reference')
    p.add_argument('--environment',default='local',help='Orca environment, T3 data directory or Multica workspace ID')
    p.add_argument('--project',help='Registered local Swarm project alias')
    p.add_argument('--event',help='Stable, unique source event ID for deduplication')
    g=p.add_mutually_exclusive_group()
    g.add_argument('--bind',metavar='RUN')
    g.add_argument('--goal')
    g.add_argument('--list',action='store_true')
    args=p.parse_args()
    ident,project,kind=resolve(args.source,args.environment,args.reference)
    ref=json.dumps([args.environment,kind,ident],separators=(',',':'))
    ctl=os.getenv('SWARMCTL','swarmctl')
    if args.list:
        print(json.dumps(invoke(ctl,'list',args.source,ref),ensure_ascii=False,indent=2));return
    if args.bind:
        run=invoke(ctl,'bind',args.bind,args.source,ref)
    elif args.goal:
        if not args.event or not args.project:
            p.error('provide --event and --project; a business project may span several repos')
        key=hashlib.sha256(json.dumps([args.source,ref,args.event]).encode()).hexdigest()
        run=invoke(ctl,'run','--project',args.project,'--key',key,'--source',args.source,'--ref',ref,'--',args.goal)
    else:
        print(json.dumps(dict(source=args.source,ref=ref,project_hint=project,kind=kind),ensure_ascii=False));return
    print(json.dumps(dict(run_id=run['id'],state=run['state'],reference=ref),ensure_ascii=False))

if __name__=='__main__':
    main()
