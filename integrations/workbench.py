#!/usr/bin/env python3
"""Read an existing native Demo session without starting a host or submitting work."""
import argparse
import json
import os
import re
import subprocess
import uuid


def invoke(*args):
    result = subprocess.run(args, check=True, capture_output=True, text=True, timeout=40)
    return json.loads(result.stdout)


def native_query(p, args, ctl):
    """Address only an existing Demo session. No host lookup or fallback to submit."""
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
    p.add_argument('reference', help='chat UUID, ACP sessionId or Profile sessionID')
    p.add_argument('--environment',default='local',help='T3 ACP namespace or Multica workspace ID')
    p.add_argument('--bot', help='Pinned local Orca Bot UUID for --native')
    p.add_argument('--agent', help='Multica Agent UUID for --native')
    p.add_argument('--after', help='Last cursor of this Run for --native status')
    p.add_argument('--native', required=True, choices=['status', 'history'])
    native_query(p, p.parse_args(), os.getenv('SWARMCTL', 'swarmctl'))


if __name__ == '__main__':
    main()
