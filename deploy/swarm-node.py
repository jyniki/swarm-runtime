#!/usr/bin/env python3
"""Read-only Linux SSH worker. Configured locally, no remote user shell commands."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import urllib.parse

os.umask(0o077)
base = Path(os.environ.get('SWARM_HOME', '~/.local/share/swarm')).expanduser()
raw = sys.stdin.buffer.read(4194305)
if len(raw)>4194304 or len(sys.argv)!=2 or sys.argv[1] not in ('node-exec','node-receipt'):
    raise SystemExit('invalid command')
job = json.loads(raw)
if job.get('protocol')!='swarm/2': raise SystemExit('node protocol mismatch')
cfg=json.loads((base/'node.json').read_text())
if cfg.get('format')!='swarm/2': raise SystemExit('node configuration mismatch')
job_id = job['ID']
if not re.fullmatch('[a-f0-9]{24}', job_id) or job['Task'].get('write') or not job['Origin']:
    raise SystemExit('read-only jobs with known origin required')
record = base/'node-jobs'/job_id
output = record/'receipt.json'
fp = hashlib.sha256(raw).hexdigest()
if output.is_file():
    prior=json.loads(output.read_bytes())
    if prior.get('protocol')!='swarm/2' or prior['ID']!=job_id or prior['Fingerprint'] != fp: raise SystemExit('attempt id reused')
    print(json.dumps(prior));sys.exit(0)
if sys.argv[1]=='node-receipt':raise SystemExit('no receipt')
record.mkdir(parents=True,exist_ok=False)
resp={'protocol':'swarm/2','ID':job_id, 'Fingerprint':fp, 'Result':{}, 'Error':''}
path=str(Path.home()/'.local/bin')+':'+os.environ['PATH']
env=dict(HOME=str(Path.home()),PATH=path,GIT_TERMINAL_PROMPT='0',GIT_NO_LAZY_FETCH='1',GIT_CONFIG_GLOBAL='/dev/null',GIT_CONFIG_NOSYSTEM='1')
def run(args,cwd,timeout=20,environment=env):
    with tempfile.TemporaryFile() as stream:
        p=subprocess.Popen(args,cwd=cwd,env=environment,stdin=subprocess.DEVNULL,stdout=stream,stderr=subprocess.DEVNULL,start_new_session=True)
        try:p.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            import signal
            os.killpg(p.pid,signal.SIGKILL);p.wait();raise ValueError('execution timeout')
        if p.returncode:raise ValueError('process failed: '+Path(args[0]).name)
        stream.seek(0);data=stream.read(16777217)
        if len(data)>16777216:raise ValueError('output too large')
        return data.decode().strip()
def git(root,*args):
    return run(['git','-c','core.hooksPath=/dev/null','-c','core.fsmonitor=false',*args],root)
def execute():
    repo=Path(cfg['projects'][job['Project']]).expanduser().resolve(strict=True)
    if Path(git(repo,'rev-parse','--show-toplevel'))!=repo:raise ValueError('invalid Git root')
    remote=git(repo,'remote','get-url','origin')
    if '://' not in remote and re.match(r'^(?:[^/@]+@)?[^/:]+:',remote):remote='ssh://'+remote.replace(':','/',1)
    u=urllib.parse.urlsplit(remote)
    key=u.hostname.lower()+(':'+str(u.port) if u.port else '')+'/'+u.path.strip('/').removesuffix('.git')
    if hashlib.sha256(key.encode()).hexdigest()!=job['Origin']:raise ValueError('origin mismatch')
    sha=job['Base']
    if not re.fullmatch('[0-9a-f]{40}|[0-9a-f]{64}',sha) or git(repo,'rev-parse','--verify',sha+'^{commit}')!=sha:raise ValueError('missing SHA')
    t=job['Task'];timeout=min(int(cfg.get('timeout',300)),int(job['Timeout']))
    wd=record/'checkout';git(repo,'worktree','add','--detach',str(wd),sha)
    try:
        if t.get('action') in ('','jcode',None):
            raise ValueError('Model jobs require the Go node with SW-022 dual-group preflight')
        else:
            text=run(cfg['actions'][t['action']],wd,timeout)
        if git(wd,'status','--porcelain') or git(wd,'rev-parse','HEAD')!=sha:raise ValueError('read-only job modified checkout')
        resp['Result'].update(text=text[:8000],passed=True,engine='git')
    finally:git(repo,'worktree','remove','--force',str(wd))
try:execute()
except Exception as e:resp['Error']=str(e)[:300] if isinstance(e,ValueError) else type(e).__name__
with (record/'pending').open('x') as stream:
    json.dump(resp,stream);stream.flush();os.fsync(stream.fileno())
(record/'pending').replace(output)
print(json.dumps(resp))
