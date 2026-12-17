#!/usr/bin/env python3
"""Demo ACP provider. Session bindings live in the isolated Swarm coordinator."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import uuid

settings = json.loads(Path(sys.argv[1]).read_text())
repo = Path(settings['repo']).resolve()
env = dict(os.environ, SWARM_HOME=settings['state'], SWARM_ADDR=settings['addr'])
if repo.parent != Path(sys.argv[1]).resolve().parent or repo.name != 'demo':
    raise ValueError('Invalid demo checkout')


def session(sid, op, *args):
    r = subprocess.run([settings['ctl'], 'demo-session', 't3', 'local', sid, op, *args],
                       cwd=repo, env=env, capture_output=True, text=True, timeout=25, check=True)
    return json.loads(r.stdout)


def send(**msg):
    print(json.dumps(dict(jsonrpc='2.0', **msg)), flush=True)


def answer(sid, text):
    send(method='session/update', params=dict(sessionId=sid, update=dict(
        sessionUpdate='agent_message_chunk', content=dict(type='text', text=text))))


def run(sid, msg):
    if 'SWARM_DEMO_STATUS' in msg:
        return json.dumps(session(sid, 'status'))
    if 'SWARM_DEMO_CHECK' not in msg:
        raise ValueError('Use SWARM_DEMO_CHECK or SWARM_DEMO_STATUS')
    view = session(sid, 'start')
    rid = view['run_id']
    answer(sid, f'Swarm run={rid}\n')
    for _ in range(100):
        if view['verified']:
            return f"SWARM_OK run={rid} 100 cases passed; integration verified; {view['state']}"
        if view['state'] in ('blocked', 'cancelled', 'paused', 'ready', 'awaiting_review'):
            break
        time.sleep(.1)
        view = session(sid, 'status', str(view['cursor']))
    return f"run={rid} state={view['state']}; verification not confirmed"


sessions = {}
for line in sys.stdin:
    req = json.loads(line)
    m = req.get('method', '')
    p = req.get('params', {})
    with open(repo.parent/'methods.txt', 'a') as f:
        print(m, file=f)
    if 'id' not in req:
        continue
    try:
        if m == 'initialize':
            result = dict(protocolVersion=1, agentInfo=dict(name='swarm-demo', title='Swarm Demo',
                          version='0.2.0'), authMethods=[], agentCapabilities={'loadSession': True})
        elif m in ('session/new', 'session/load'):
            loading = m == 'session/load'
            sid = p['sessionId'] if loading else uuid.uuid4().hex
            if not re.fullmatch('[a-f0-9]{32}', sid):
                raise ValueError('invalid session')
            sessions[sid] = Path(p['cwd']).resolve()
            result = dict(models=dict(currentModelId='swarm', availableModels=[dict(modelId='swarm', name='Swarm')]))
            if loading:
                if sessions[sid] != repo:
                    raise ValueError('not a demo session')
                answer(sid, json.dumps(session(sid, 'status')))
            else:
                result['sessionId'] = sid
        elif m in ('session/set_model', 'session/set_mode'):
            result = {}
        elif m == 'session/prompt':
            sid = p['sessionId']
            if sessions.get(sid) != repo:
                raise ValueError('Only the synthetic demo is enabled')
            msg = ' '.join(c.get('text', '') for c in p.get('prompt', []))
            answer(sid, run(sid, msg))
            result = dict(stopReason='end_turn')
        else:
            send(id=req['id'], error=dict(code=-32601, message='Unsupported'))
            continue
        send(id=req['id'], result=result)
    except Exception as exc:
        send(id=req['id'], error=dict(code=-32603, message=str(exc)[:240]))
