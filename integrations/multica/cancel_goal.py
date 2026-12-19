#!/usr/bin/env python3
"""Apply one verified Multica member cancellation to an isolated local Goal Demo."""
import argparse
import hashlib
from http.client import HTTPException
import json
import os
from pathlib import Path
import re
import time

from confirm_cancel import UUID, private_dir, private_read, request, require, verify_member


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, required=True, help='private Multica Demo directory')
    parser.add_argument('--runtime', type=Path, required=True, help='independent private Runtime Demo directory')
    parser.add_argument('--address', required=True, help='trusted Runtime loopback address')
    parser.add_argument('--issue', required=True)
    parser.add_argument('--task', required=True)
    parser.add_argument('--run', required=True)
    a = parser.parse_args()
    require(UUID.fullmatch(a.issue) and UUID.fullmatch(a.task) and re.fullmatch('[0-9a-f]{24}', a.run),
            'invalid identifiers')
    for directory in (a.root, a.runtime, a.runtime/'state'):
        require(directory.is_absolute(), 'absolute path required')
        private_dir(directory)
    cfg = json.loads(private_read(a.root/'adapter.json'))
    approval = cfg['goals'][a.issue]
    state = a.runtime/'state'
    require(approval.get('member_cancel') is True and approval['project']=='demo'
            and cfg['runtime_grant']==str(state/'multica.json') and cfg['addr']==a.address
            and all(UUID.fullmatch(cfg[k]) for k in ('workspace','project','agent')),
            'not an opted-in Goal Demo')
    settings = json.loads(private_read(state/'config.json'))
    require(not settings.get('roots') and not settings.get('nodes')
            and settings['projects']=={'demo':str(a.runtime/'demo')}
            and settings['worktrees']==str(a.runtime/'trees') and not settings.get('studio_demo'),
            'not an isolated Goal instance')
    port, completed = verify_member(cfg, a.issue, a.task, approval['title'], first_only=True)
    proof = a.root/f'cancel-{a.task}'
    require(not proof.exists(), 'receipt already claimed')
    # Owner-side only. The Profile never receives the member or the local admin token.
    token = private_read(state/'api.token').decode().strip()
    require(re.fullmatch('[0-9a-f]{48}',token) and settings['instance']==hashlib.sha256(token.encode()).hexdigest()[:24],
            'invalid demo instance')
    sid = hashlib.sha256(f"{cfg['workspace']}:{cfg['agent']}:{a.issue}".encode()).hexdigest()[:32]
    reference = hashlib.sha256(('multica-ses_'+sid).encode()).hexdigest()
    path = '/v1/runs/'+a.run
    run = request(port,token,path)
    req = run['request']
    require(run['id']==a.run and run['path']==str(a.runtime/'demo') and req['source']=='multica'
            and req['reference']==reference and req['base']==approval['base'] and req['project']=='demo'
            and req['goal']==approval['title'] and req['commander']=='codex' and req['mode']=='local'
            and run.get('goal') and run['revision']==1 and run['epoch']==1
            and run['state'] in ('queued','running') and not run.get('cancel_requested')
            and not any(row['status']=='unknown' for row in run.get('attempts') or []),
            'no active original Goal for this issue')
    require(0 <= time.time()-completed.timestamp() < 5,'expired member cancellation')
    proof.mkdir(mode=0o700)
    try:
        result = request(port,token,path+'/commands',key='multica-cancel-'+a.task,
                         payload=dict(op='cancel',epoch=run['epoch'],revision=run['revision']))
        require(result['id']==a.run and result['state'] in ('cancelling','cancelled'), 'unexpected cancel response')
    except (OSError, ValueError, HTTPException, KeyError, TypeError, SystemExit):
        raise SystemExit('cancellation unconfirmed; inspect the original Run, do not replay') from None
    print('Goal cancellation acknowledged; verify the terminal state')


if __name__=='__main__':
    os.umask(0o077)
    try:
        main()
    except (OSError, ValueError, TypeError, KeyError, AttributeError, HTTPException):
        raise SystemExit('invalid local Goal cancellation evidence') from None
