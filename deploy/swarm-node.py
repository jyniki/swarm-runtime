#!/usr/bin/env python3
"""Read-only Linux SSH worker. Configured locally, no remote user shell commands."""
import hashlib
import json
import os
from pathlib import Path
import re
import platform
import subprocess
import sys
import tempfile
import urllib.parse

os.umask(0o077)
base = Path(os.environ.get('SWARM_HOME', '~/.local/share/swarm')).expanduser()
raw = sys.stdin.buffer.read(4194305)
if len(raw)>4194304 or len(sys.argv)!=2 or sys.argv[1] not in ('node-probe','node-exec','node-receipt'):
    raise SystemExit('invalid command')
job = json.loads(raw)
if job.get('protocol')!='swarm/4': raise SystemExit('node protocol mismatch')
config_bytes = (base/'node.json').read_bytes()
cfg = json.loads(config_bytes)
if cfg.get('format')!='swarm/4': raise SystemExit('node configuration mismatch')
bindings = dict(commander_adapter='codex', worker_adapter='jcode', provider_profile='magpie')
if any(cfg.get(k) != v for k, v in bindings.items()): raise SystemExit('node adapter contract mismatch')
if any(job.get(k) != v for k, v in bindings.items()): raise SystemExit('job adapter contract mismatch')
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
def project(name, origin, sha):
    repo=Path(cfg['projects'][name]).expanduser().resolve(strict=True)
    if Path(git(repo,'rev-parse','--show-toplevel'))!=repo:raise ValueError('invalid Git root')
    remote=git(repo,'remote','get-url','origin')
    if '://' not in remote and re.match(r'^(?:[^/@]+@)?[^/:]+:',remote):remote='ssh://'+remote.replace(':','/',1)
    u=urllib.parse.urlsplit(remote)
    key=u.hostname.lower()+(':'+str(u.port) if u.port else '')+'/'+u.path.strip('/').removesuffix('.git')
    if hashlib.sha256(key.encode()).hexdigest()!=origin:raise ValueError('origin mismatch')
    if not re.fullmatch('[0-9a-f]{40}|[0-9a-f]{64}',sha) or git(repo,'rev-parse','--verify',sha+'^{commit}')!=sha:raise ValueError('missing SHA')
    return repo

# Temporary Python test peers cannot execute model jobs or publish candidates.
# Reject identity and policy mismatches before making a job directory.
version = '4.0.0-alpha.1'
instance = hashlib.sha256(str(base.resolve()).encode()+config_bytes).hexdigest()[:24]
if job.get('version') != version:
    raise SystemExit('incompatible node version')
if sys.argv[1]=='node-probe':
    if not re.fullmatch('[a-f0-9]{24}',job.get('nonce','')):
        raise SystemExit('invalid probe')
    report = dict(protocol='swarm/4',version=version,instance=instance,
                  challenge=hashlib.sha256(raw).hexdigest(),engine='python-readonly',
                  os=platform.system().lower(),arch=platform.machine(),candidate_push=False, **bindings)
    try:
        if job['write'] or job.get('model_policy') or job.get('action') == 'jcode' or (job.get('action') and job['action'] not in cfg['actions']):
            raise ValueError('unsupported node capability')
        project(job['project'],job['origin'],job['base'])
        report.update(origin=job['origin'],base=job['base'])
    except Exception:
        report['error']='git baseline, project or capability mismatch'
    print(json.dumps(report))
    sys.exit(0)
if job.get('instance')!=instance:
    raise SystemExit('node instance mismatch')
job_id = job['ID']
if not re.fullmatch('[a-f0-9]{24}', job_id) or job['Task'].get('write') or not job['Origin']:
    raise SystemExit('read-only jobs with known origin required')
action = job['Task'].get('action')
if job.get('model_policy') or not action or action == 'jcode' or action not in cfg['actions']:
    raise SystemExit('registered fixed actions only')
record = base/'node-jobs'/job_id
output = record/'receipt.json'
fp = hashlib.sha256(raw).hexdigest()
if output.is_file():
    prior=json.loads(output.read_bytes())
    if prior.get('protocol')!='swarm/4' or prior['ID']!=job_id or prior['Fingerprint'] != fp: raise SystemExit('attempt id reused')
    print(json.dumps(prior));sys.exit(0)
if sys.argv[1]=='node-receipt':raise SystemExit('no receipt')
record.mkdir(parents=True,exist_ok=False)
resp={'protocol':'swarm/4','ID':job_id, 'Fingerprint':fp, 'Result':{}, 'Error':''}
def execute():
    sha=job['Base']
    repo=project(job['Project'],job['Origin'],sha)
    timeout=min(int(cfg.get('timeout',300)),int(job['Timeout']))
    wd=record/'checkout';git(repo,'worktree','add','--detach',str(wd),sha)
    try:
        text=run(cfg['actions'][action],wd,timeout)
        if git(wd,'status','--porcelain') or git(wd,'rev-parse','HEAD')!=sha:raise ValueError('read-only job modified checkout')
        resp['Result'].update(text=text[:8000],passed=True,engine='git')
    finally:git(repo,'worktree','remove','--force',str(wd))
try:execute()
except Exception as e:resp['Error']=str(e)[:300] if isinstance(e,ValueError) else type(e).__name__
with (record/'pending').open('x') as stream:
    json.dump(resp,stream);stream.flush();os.fsync(stream.fileno())
(record/'pending').replace(output)
print(json.dumps(resp))
