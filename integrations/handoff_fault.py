#!/usr/bin/env python3
"""Exercise real coordinator handoffs without exposing any model executable or credentials."""
import argparse
import hashlib
import route_fixture
import contextlib
import http.client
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


# These executables only support the two handoff/review response formats used
# by the current adapters; they must never be used for real model work.
COMMANDER = '''
import json, pathlib, sys, os, http.client
kind = sys.argv[1]
root = pathlib.Path(__file__).parent
payload = json.loads(sys.stdin.read().split('Snapshot: ', 1)[1])
r = payload['run']
phase = r['attempts'][-1]['kind']
assert phase in ('handoff','review')
assert r['request']['goal']=='isolated transfer drill'
assert r['request']['checks']==['verify']
assert r['request']['acceptance']=='retain all completed steps'
assert payload['remaining_worker_requests']==8
assert all(a['status']=='done' for a in r['attempts'] if a['kind']=='worker')
with (root/'decisions').open('a') as f:
    print(kind, phase, r['epoch'], file=f)
if phase=='review':
    assert len(payload['patches'])==1 and '+step3' in payload['patches'][0]
    assert r['attempts'][-2]['result']['passed']
decision = json.dumps(dict(accepted=True, reason=kind+' '+phase+' accepted', tasks=[], selections={}))
assert kind == 'codex' and phase == 'review'
model = sys.argv[sys.argv.index('--model')+1]
assert model == 'openai/gpt-6.3-astra'
overrides = dict(value.split('=', 1) for flag, value in zip(sys.argv, sys.argv[1:]) if flag == '-c')
assert overrides.get('analytics.enabled') == 'false'
toml=(pathlib.Path(os.environ['CODEX_HOME'])/'config.toml').read_text()
addr=toml.split('base_url = "http://')[1].split('/v1')[0]
conn=http.client.HTTPConnection(addr,timeout=5)
conn.request('POST','/v1/responses',json.dumps({'model':model,'input':'Check fixture','reasoning':{'effort':'low'}}),{'Authorization':'Bearer '+os.environ['SWARM_PROXY']})
assert conn.getresponse().status==200
conn.close()
pathlib.Path(sys.argv[sys.argv.index('--output-last-message')+1]).write_text(decision)
'''

WORKER = '''
from pathlib import Path
import sys, time
root = Path(__file__).parent
step = sys.argv[1]
with (root/'workers').open('a') as f: print(step, file=f)
(root/(step+'.started')).touch(exist_ok=False)
for _ in range(500):
    if (root/(step+'.release')).is_file(): break
    time.sleep(.04)
else: raise TimeoutError(step)
Path(step).write_text(step+'\\n')
'''


def eventually(test, timeout=12):
    until = time.monotonic()+timeout
    while time.monotonic() < until:
        row = test()
        if row:
            return row
        time.sleep(.06)
    raise TimeoutError('condition not observed')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', nargs='?', type=Path, default=Path('bin/swarmctl'))
    ctl = parser.parse_args().binary.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix='swarm-handoff-') as tmp, contextlib.ExitStack() as stack:
        root = Path(tmp).resolve()
        src = root/'demo'
        src.mkdir()
        state = root/'state'
        commands = root/'bin'
        commands.mkdir()
        with socket.socket() as sock:
            sock.bind(('127.0.0.1',0))
            port = sock.getsockname()[1]
        # PATH contains no real Agent, shell integration or runtime client.
        (commands/'git').symlink_to(Path(shutil.which('git')).resolve())
        for binary in ['codex', 'claude']:
            f = commands/binary
            f.write_text('#!/bin/sh\nexec '+shlex.join([sys.executable, '-I', '-B', str(root/'planner.py'), binary])+' "$@"\n')
            f.chmod(0o700)
        (root/'planner.py').write_text(COMMANDER)
        (root/'worker.py').write_text(WORKER)
        env = dict(HOME=str(root), SWARM_HOME=str(state), SWARM_ADDR=f'127.0.0.1:{port}',
                   PATH=str(commands), GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')

        env.update(route_fixture.KEYS)

        def execute(*args, data=None):
            return subprocess.check_output(args, env=env, cwd=src, input=data, text=True, timeout=15)

        def cli(*args, data=None):
            return json.loads(execute(ctl,*args,data=data))

        def stop(p):
            if p.poll() is None:
                p.terminate()
                try:
                    p.wait(timeout=6)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait(timeout=5)

        def start():
            p = subprocess.Popen([ctl,'serve'], cwd=src, env=env)
            stack.callback(stop,p)

            def listening():
                if p.poll() is not None:
                    raise RuntimeError('server failed')
                try:
                    with socket.create_connection(('127.0.0.1',port),timeout=.2):
                        return True
                except OSError:
                    return False
            eventually(listening)
            return p

        execute('git','init','-q')
        (src/'README').write_text('Synthetic transfer drill\n')
        execute('git','add','README')
        execute('git','-c','user.name=demo','-c','user.email=test@example.invalid','-c',
                'core.hooksPath=/dev/null','commit','-qm','base')
        execute(ctl,'init','--project',src)
        setting = state/'config.json'
        conf = json.loads(setting.read_text())
        tasks = []
        for i in range(1,4):
            step = 'step'+str(i)
            conf['actions'][step]=[sys.executable, '-I', '-B', str(root/'worker.py'), step]
            tasks.append(dict(id=step, goal='complete '+step, action=step, write=[step],
                              depends=['step'+str(i-1)] if i>1 else []))
        check = "from pathlib import Path; assert all(Path('step'+str(i)).read_text().strip()=='step'+str(i) for i in range(1,4))"
        conf.update(providers=route_fixture.endpoints(stack.enter_context(route_fixture.Loopback(route_fixture.Provider)).url),workspace='git', worktrees=str(root/'trees'), require_checks=True,
                    checks={'verify':[sys.executable,'-I','-B','-c',check]}, max_inference_requests=8)
        setting.write_text(json.dumps(conf))
        p = start()
        body = json.dumps(dict(project='demo',goal='isolated transfer drill',commander='codex',
                               mode='local',checks=['verify'],tasks=tasks,acceptance='retain all completed steps'))
        rid = cli('submit','-','--key','original',data=body)['id']
        for i in range(1,4):
            new = 'claude-code'
            eventually((root/f'step{i}.started').exists)
            before = cli('inspect',rid)
            assert before['request']['commander']=='codex'
            assert before['epoch']==1 and before['phase']=='execute'
            active = before['attempts'][-1]
            assert active['status']=='running' and active['task']==f'step{i}'
            for _ in range(2):
                rejected = subprocess.run([ctl,'switch',rid,new,'--key',f'transfer-{i}'],env=env,cwd=src,capture_output=True,timeout=10)
                assert rejected.returncode and b'unsupported goal command' in rejected.stderr
                after=cli('inspect',rid)
                assert after['state']=='running' and after['epoch']==1
                assert after['attempts'][-1]['id']==active['id']
            client = http.client.HTTPConnection('127.0.0.1',port,timeout=4)
            try:
                client.request('POST',f'/v1/runs/{rid}/commands',
                               body=json.dumps(dict(op='cancel',epoch=0,revision=before['revision'])),
                               headers={'X-Swarm-Protocol':'swarm/6','X-Swarm-Instance':hashlib.sha256((state/'api.token').read_bytes()).hexdigest()[:24],
                                        'Authorization':'Bearer '+(state/'api.token').read_text().strip(),
                                        'Content-Type':'application/json','Idempotency-Key':f'stale-{i}'})
                response=client.getresponse()
                assert response.status==409 and b'stale' in response.read()
            finally:
                client.close()
            assert cli('pause',rid)['state']=='pausing'
            (root/f'step{i}.release').touch()
            paused=cli('wait',rid,'15')
            assert paused['state']=='paused'
            if i < 3: cli('resume',rid)
        assert paused['state']=='paused' and paused['request']['commander']=='codex'
        assert paused['attempts'][-1]['status']=='done' and not paused.get('pending_commander')
        assert paused['epoch']==1
        p.kill()
        p.wait(timeout=6)
        start()
        assert cli('submit','-','--key','original',data=body)['state']=='paused'
        cli('resume',rid)
        final=cli('wait',rid,'15')
        assert final['state']=='ready' and final['request']['commander']=='codex'
        assert final['epoch']==1 and final['summary']=='codex review accepted'
        assert [x['status'] for x in final['attempts'] if x['kind']=='worker']==['done']*3
        assert (root/'workers').read_text().splitlines()==['step1','step2','step3']
        assert (root/'decisions').read_text().splitlines()==[
            'codex review 1']
        assert execute('git','status','--porcelain')==''
        print('PASS: unapproved switch refused before launching Claude, simulated Codex relay, three stale commands rejected, '
              'explicit pause held through restart, three workers executed once, checks and review passed')


if __name__=='__main__':
    main()
