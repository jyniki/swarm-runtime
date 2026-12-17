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
job_id = job['ID']
if not re.fullmatch('[a-f0-9]{24}', job_id) or job['Task'].get('write') or not job['Origin']:
    raise SystemExit('read-only jobs with known origin required')
record = base/'node-jobs'/job_id
output = record/'receipt.json'
fp = hashlib.sha256(raw).hexdigest()
if output.is_file():
    prior=json.loads(output.read_bytes())
    if prior['Fingerprint'] != fp: raise SystemExit('attempt id reused')
    print(json.dumps(prior));sys.exit(0)
if sys.argv[1]=='node-receipt':raise SystemExit('no receipt')
record.mkdir(parents=True,exist_ok=False)
resp={'ID':job_id, 'Fingerprint':fp, 'Result':{}, 'Error':''}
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
    cfg=json.loads((base/'node.json').read_text())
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
            if not cfg.get('allow_jcode'):raise ValueError('node does not allow model jobs')
            group=cfg.get('group','group/swarm-auto')
            if not re.fullmatch(r'[A-Za-z0-9_./-]+',group):raise ValueError('invalid group')
            with tempfile.TemporaryDirectory(dir=record) as h:
                import http.server,threading,http.client
                routes=[];limit=min(4,job['Requests']);lock=threading.Lock()
                class Proxy(http.server.BaseHTTPRequestHandler):
                    def log_message(self,*a):pass
                    def do_POST(self):
                        size=int(self.headers.get('Content-Length','0'))
                        if self.path!='/v1/chat/completions' or not 0<size<=16777216 or self.headers.get('Authorization')!='Bearer '+job_id:self.send_error(403);return
                        payload=self.rfile.read(size);body=json.loads(payload)
                        with lock:
                            if len(routes)>=limit or body['model']!=group:self.send_error(403);return
                            row=dict(model=group,requested_effort=body.get('reasoning_effort','unknown'),sent_effort='unknown',target_effort='unknown',served_model='unknown',status=0);routes.append(row)
                        conn=http.client.HTTPConnection('127.0.0.1',3425,timeout=timeout)
                        try:
                            headers={'Content-Type':'application/json','User-Agent':'swarm/'+job_id}
                            if os.getenv('SWARM_MAGPIE_KEY'):headers['Authorization']='Bearer '+os.environ['SWARM_MAGPIE_KEY']
                            conn.request('POST',self.path,payload,headers);reply=conn.getresponse();row['status']=reply.status
                            self.send_response(reply.status);self.send_header('Content-Type',reply.getheader('Content-Type','text/event-stream'));self.end_headers()
                            for line in reply:self.wfile.write(line);self.wfile.flush()
                        finally:conn.close()
                with http.server.ThreadingHTTPServer(('127.0.0.1',0),Proxy) as httpd:
                    threading.Thread(target=httpd.serve_forever,daemon=True).start()
                    (Path(h)/'config.toml').write_text('[providers.magpie]\ntype="openai-compatible"\nbase_url="http://127.0.0.1:%d/v1"\napi_key_env="LOCAL_ID"\nsupports_reasoning_effort=true\n'%httpd.server_port)
                    penv=dict(PATH=path,HOME=h,JCODE_HOME=h,JCODE_NO_TELEMETRY='1',NO_PROXY='127.0.0.1',LOCAL_ID=job_id)
                    prompt=json.dumps({'task':t['goal'],'acceptance':t.get('acceptance'),'context':job.get('Instructions'),'previous':job.get('Previous')})+' Read only within current repository.'
                    try:lines=run(['jcode','--no-update','--provider-profile','magpie','--model',group,'--tools','read,grep,glob','run','--ndjson','--effort','medium',prompt],wd,timeout,penv)
                    finally:httpd.shutdown()
                text=next(x['text'] for x in map(json.loads,lines.splitlines()) if x['type']=='done')
                if not routes:raise ValueError('no gateway requests')
                resp['Result']['routes']=routes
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
