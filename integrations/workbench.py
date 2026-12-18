#!/usr/bin/env python3
"""Bridge existing workbench records to a Swarm run. No workbench writes."""
import argparse
import hashlib
import json
import os
import re
import subprocess
import uuid
from pathlib import Path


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


def native_query(p, args, ctl):
    """Address only an existing Demo session. No host lookup or fallback to submit."""
    if args.project is not None or args.event is not None:
        p.error('--native cannot submit work; omit --project and --event')
    if args.bot is not None and args.source != 'orca':
        p.error('--bot is only valid with orca')
    if args.agent is not None and args.source != 'multica':
        p.error('--agent is only valid with multica')

    def exact_uuid(value, name):
        try:
            normalized = str(uuid.UUID(value or ''))
        except ValueError:
            p.error(f'provide a valid {name} UUID')
        if value.lower() != normalized:
            p.error(f'provide a hyphenated {name} UUID')
        return normalized

    env, conversation = args.environment, args.reference
    if args.source == 'orca':
        if env != 'local':
            p.error('only local Orca bot sessions are supported')
        env = 'orca-' + exact_uuid(args.bot, 'Bot')
        conversation = exact_uuid(conversation, 'chat')
    elif args.source == 'multica':
        env = exact_uuid(env, 'workspace (--environment)')
        agent = exact_uuid(args.agent, 'Agent')
        if not re.fullmatch(r'ses_[0-9a-f]{32}', conversation):
            p.error('provide the Multica Demo Profile sessionID, not an issue or task ID')
        conversation = agent + ':' + conversation
    elif not re.fullmatch(r'[0-9a-f]{24}', conversation):
        p.error('provide the Swarm ACP sessionId, not the T3 thread ID')

    command = [ctl, 'demo-session', args.source, env, conversation, args.native]
    if args.after is not None:
        if args.native != 'status' or not re.fullmatch(r'[0-9]+', args.after):
            p.error('--after requires --native status and an unsigned decimal cursor')
        command.append(args.after)
    try:
        result = invoke(*command)
    except (OSError, subprocess.SubprocessError, ValueError):
        p.error('Demo lookup failed; check coordinator, session identity and cursor. No work submitted.')
    print(json.dumps(result, ensure_ascii=False, indent=2))


def main():
    p = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    p.add_argument('source',choices=['orca','t3','multica'])
    p.add_argument('reference', help='Legacy record, or with --native: chat UUID, ACP sessionId or Profile sessionID')
    p.add_argument('--environment',default='local',help='Orca environment, T3 data directory (ACP namespace with --native) or Multica workspace ID')
    p.add_argument('--bot', help='Pinned local Orca Bot UUID for --native')
    p.add_argument('--agent', help='Multica Agent UUID for --native')
    p.add_argument('--after', help='Last cursor of this Run for --native status')
    p.add_argument('--project',help='Registered local Swarm project alias')
    p.add_argument('--event',help='Stable, unique source event ID for deduplication')
    g=p.add_mutually_exclusive_group()
    g.add_argument('--bind',metavar='RUN')
    g.add_argument('--goal')
    g.add_argument('--list',action='store_true')
    g.add_argument('--native', choices=['status', 'history'], help='Read an existing native Demo session only')
    args=p.parse_args()
    ctl=os.getenv('SWARMCTL','swarmctl')
    if args.native:
        native_query(p, args, ctl)
        return
    if any(value is not None for value in (args.bot, args.agent, args.after)):
        p.error('--bot, --agent and --after require --native')
    ident,project,kind=resolve(args.source,args.environment,args.reference)
    ref=json.dumps([args.environment,kind,ident],separators=(',',':'))
    if args.list:
        print(json.dumps(invoke(ctl, 'list', args.source, ref), ensure_ascii=False, indent=2))
        return
    if args.bind:
        run=invoke(ctl,'bind',args.bind,args.source,ref)
    elif args.goal:
        if not args.event or not args.project:
            p.error('provide --event and --project; a business project may span several repos')
        key=hashlib.sha256(json.dumps([args.source,ref,args.event]).encode()).hexdigest()
        run=invoke(ctl,'run','--project',args.project,'--key',key,'--source',args.source,'--ref',ref,'--',args.goal)
    else:
        print(json.dumps({'source': args.source, 'ref': ref, 'project_hint': project, 'kind': kind},
                         ensure_ascii=False))
        return
    print(json.dumps({'run_id': run['id'], 'state': run['state'], 'reference': ref}, ensure_ascii=False))

if __name__=='__main__':
    main()
