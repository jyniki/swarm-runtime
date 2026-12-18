#!/usr/bin/env python3
"""Offline Jcode execution and Magpie replay. Never uses the operator's model endpoint."""
import argparse
import collections
import contextlib
from datetime import datetime
import http.client
import http.server
import json
import math
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import subprocess
import tempfile
import threading
import time
import uuid


class Fixture(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, data):
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.end_headers()
        self.wfile.write(json.dumps(data).encode())

    def do_GET(self):
        self.reply({'object':'list', 'data':[{'id':m,'object':'model'} for m in self.server.models]})

    def do_POST(self):
        body=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if self.path!='/v1/chat/completions' or body['model'] not in self.server.models:
            self.send_error(400);return
        if self.server.routing:
            self.replay(body);return
        texts=str(body['messages'])
        ids=set(re.findall(r'WORKER_(\d+)_ONLY',texts))
        if len(ids)!=1 or 'swarm-local-route:' in texts:
            self.server.errors.append('unexpected/foreign task marker')
            self.send_error(403);return
        n=int(ids.pop())
        key=f'out-{n}.txt'
        done=any(m['role']=='tool' for m in body['messages'])
        with self.server.lock:
            self.server.counts[n]+=1
            count=self.server.counts[n]
            self.server.live+=1
            self.server.peak=max(self.server.peak,self.server.live)
        try:
            if count>2 or done!=(count==2):
                self.server.errors.append('unexpected tool loop');self.send_error(400);return
            if {t['function']['name'] for t in body['tools']}!={'write'}:
                self.server.errors.append('tool allowlist mismatch');self.send_error(400);return
            if body.get('reasoning_effort')!='medium':
                self.server.errors.append('wrong effort');self.send_error(400);return
            time.sleep(.12)
            args=json.dumps(dict(file_path=key,content=f'{n}:synthetic\n',intent='Add demo marker'))
            delta={'role':'assistant','content':f'done-{n}'} if done else {'role':'assistant','tool_calls':[{'index':0,'id':f'call_{n}','type':'function','function':{'name':'write','arguments':args}}]}
            self.send_response(200);self.send_header('Content-Type','text/event-stream');self.end_headers()
            for d,reason in [(delta,None),({},'stop' if done else 'tool_calls')]:
                chunk=dict(id=f'fake-{n}-{count}',model=body['model'],created=int(time.time()),object='chat.completion.chunk',choices=[dict(index=0,delta=d,finish_reason=reason)])
                self.wfile.write(('data: '+json.dumps(chunk)+'\n\n').encode())
            self.wfile.write(b'data: [DONE]\n\n')
        finally:
            with self.server.lock:self.server.live-=1

    def replay(self, body):
        text=' '.join(m.get('content','') for m in body['messages'])
        match=re.search(r'item-(\d+)',text)
        if not match:self.send_error(400);return
        case=int(match[1]);intent,level,mode=self.server.expected[case]
        if 'Levels:' in text:
            label='effort';answer=str(level)
        elif len(text)>200:
            label='intent';answer=str(intent)
        else:
            label='inference';answer='ok'
        self.server.records[case].append(dict(kind=label,model=body['model'],effort=body.get('reasoning_effort'),reply=answer))
        self.reply(dict(id='local-'+uuid.uuid4().hex,object='chat.completion',model=body['model'],created=int(time.time()),choices=[dict(index=0,message=dict(role='assistant',content=answer),finish_reason='stop')]))


class Upstream(http.server.ThreadingHTTPServer):
    request_queue_size=128
    def __init__(self, routing=False):
        super().__init__(('127.0.0.1',0),Fixture)
        self.routing=routing
        self.models=['deepseek/deepseek-flash','openai/gpt-6.2-sol'] if routing else ['group/swarm-auto']
        self.live=self.peak=0
        self.counts=collections.Counter();self.errors=[];self.lock=threading.Lock()
        self.records=collections.defaultdict(list);self.expected={}
        self.url=f'http://127.0.0.1:{self.server_port}/v1'
        threading.Thread(target=self.serve_forever,kwargs={'poll_interval':.03},daemon=True).start()

    def __exit__(self,*args):
        self.shutdown();super().__exit__(*args)


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1',0));return sock.getsockname()[1]


def env_for(root):
    return dict(PATH=os.environ['PATH'],HOME=str(root),JCODE_HOME=str(root/'jcode'),JCODE_NO_TELEMETRY='1',
                XDG_CONFIG_HOME=str(root/'cfg'),SWARM_HOME=str(root/'state'),SWARM_ADDR=f'127.0.0.1:{port()}',
                MAGPIE_ADDR=f'127.0.0.1:{port()}',MAGPIE_NO_ACCOUNTS='1',GIT_CONFIG_GLOBAL='/dev/null',
                GIT_CONFIG_NOSYSTEM='1',NO_PROXY='127.0.0.1,localhost',HTTP_PROXY='http://127.0.0.1:1',HTTPS_PROXY='http://127.0.0.1:1')


def command(args, env, repo, raw=None, timeout=50):
    proc=subprocess.run(args,env=env,cwd=repo,text=True,capture_output=True,timeout=timeout,input=raw)
    if proc.returncode:raise RuntimeError(f'{Path(args[0]).name} {args[1]}: {proc.stderr[-350:]}')
    return proc.stdout


@contextlib.contextmanager
def service(args, env, root, address):
    proc=subprocess.Popen(args,env=env,cwd=root,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    try:
        for _ in range(100):
            if proc.poll() is not None:raise RuntimeError('server exited')
            try:
                with socket.create_connection(('127.0.0.1', int(address.split(':')[1])),timeout=.1):break
            except OSError:time.sleep(.04)
        else:raise RuntimeError('server startup timed out')
        yield proc
    finally:
        if proc.poll() is None:
            proc.terminate()
            try:proc.wait(timeout=15)
            except subprocess.TimeoutExpired:proc.kill();proc.wait()


def replay():
    with tempfile.TemporaryDirectory(prefix='swarm-routing-') as tmp,Upstream(True) as upstream:
        root=Path(tmp).resolve();env=env_for(root)
        def mag(*args):return command(['magpie',*args],env,root)
        if 'no routing groups' not in mag('groups') or not (root/'cfg/magpie').is_dir():raise RuntimeError('Magpie isolation check failed')
        m1,m2=['local/'+m for m in upstream.models]
        mag('provider','add','local','url='+upstream.url,'key=local','list=off','models='+','.join(upstream.models))
        mag('group','add','bench','models='+m1+','+m2,'routing=order','stays=turn')
        mag('group','set','bench','classifier='+m1,'effort=auto')
        for m,description in [(m1,'simple string cleanup'),(m2,'interval algorithms')]:
            mag('group','rule','add','bench','use='+m,'intent='+description)
        results=[]
        with service(['magpie','serve'],env,root,env['MAGPIE_ADDR']):
            for intent in (1,2):
                for level in (1,2,3,4):
                    for role in ('reviewer','developer'):
                        n=len(results);upstream.expected[n]=(intent,level,role)
                        conn=http.client.HTTPConnection(env['MAGPIE_ADDR'],timeout=12)
                        content=f'item-{n} Task: '+('clean strings' if intent==1 else 'merge intervals')+f'. Label: {role}'
                        payload=dict(model='group/bench',reasoning_effort='medium',messages=[dict(role='user',content=content)])
                        conn.request('POST','/v1/chat/completions',json.dumps(payload),{'Content-Type':'application/json'})
                        resp=conn.getresponse();resp.read();conn.close()
                        rows=upstream.records[n];actual=[x for x in rows if x['kind']=='inference']
                        expect=[['low','high','high','max'],['low','medium','high','xhigh']][intent-1][level-1]
                        if resp.status!=200 or len(actual)!=1 or actual[0]['model']!=upstream.models[intent-1] or actual[0]['effort']!=expect:
                            raise RuntimeError(f'replay mismatch: intent={intent} effort={level} seen={rows}')
                        results.append(dict(intent=intent,role=role,target=['low','medium','high','xhigh'][level-1],sent=expect,model=actual[0]['model'],classifier_calls=len(rows)-1))
        return results


def sample_rss(pid, stop, usage):
    while not stop.wait(.15):
        listing=subprocess.check_output(['ps','-axo','pid=,ppid=,rss='],text=True)
        links=collections.defaultdict(list)
        for line in listing.splitlines():
            if len(line.split())!=3:continue
            child,parent,rss=map(int,line.split());links[parent].append((child,rss))
        def total(p):return sum(v+total(c) for c,v in links[p])
        usage.append(total(pid))


@contextlib.contextmanager
def isolated_checkout():
    tmp=tempfile.mkdtemp(prefix="swarm-bench-",dir="/tmp")
    try:yield tmp
    finally:
        root=Path(tmp).resolve()
        if str(root) in subprocess.check_output(['mount'],text=True):
            raise RuntimeError('remaining LayerFS mount; refuse cleanup')
        prefix=' --config '+str(root)+'/state/runs/'
        matches=[line.split(None,1) for line in subprocess.check_output(['ps','-axo','pid=,command='],text=True).splitlines() if prefix in line and 'layerfs-daemon --config ' in line]
        for pid,command_line in matches:
            def active():
                line=subprocess.run(['ps','-p',pid,'-o','command='],text=True,capture_output=True).stdout.strip()
                return prefix in line and line==command_line
            if active():
                os.kill(int(pid),signal.SIGTERM)
                for _ in range(35):
                    if not active():break
                    time.sleep(.1)
                else:raise RuntimeError('test daemon still active')
        shutil.rmtree(root)


def load(exe,mode,workspace,size):
    with isolated_checkout() as tmp,Upstream() as upstream:
        root=Path(tmp).resolve();repo=root/'sample';repo.mkdir();env=env_for(root);env['SWARM_JCODE_MODE']=mode
        def cmd(*args,raw=None):return command(list(args),env,repo,raw,timeout=135)
        if workspace=='layerfs':
            layer=shutil.which('layerfs-daemon')
            if layer and Path(layer).resolve().with_name('layerfs').exists():
                env['PATH']=str(Path(layer).resolve().parent)+os.pathsep+env['PATH']
        cmd('git','init','-q');(repo/'seed').write_text('offline fixture\n');cmd('git','add','seed')
        cmd('git','-c','core.hooksPath=/dev/null','-c','commit.gpgsign=false','-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','-qm','demo')
        cmd(exe,'init','--project',repo)
        cf=root/'state/config.json';cfg=json.loads(cf.read_text());cfg.update(workspace=workspace,parallel=size,write_slots=size,worktrees=str(root/'trees'),magpie=upstream.url,jcode_tools='write',timeout_seconds=90,max_run_seconds=120,max_inference_requests=size*2)
        cf.write_text(json.dumps(cfg));tasks=[dict(id=f'w{i}',write=[f'out-{i}.txt'],goal=f'WORKER_{i}_ONLY') for i in range(size)]
        with service([exe,'serve'],env,root,env['SWARM_ADDR']) as proc:
            stopped=threading.Event();usage=[];monitor=threading.Thread(target=sample_rss,args=(proc.pid,stopped,usage),daemon=True);monitor.start()
            try:
                t=time.monotonic();q=dict(goal='offline isolation',project='sample',commander='manual',mode='local',tasks=tasks)
                rid=json.loads(cmd(exe,'submit','-',raw=json.dumps(q)))['id']
                try:r=json.loads(cmd(exe,'wait',rid,'125'))
                except RuntimeError:
                    fail=json.loads(cmd(exe,'inspect',rid))
                    raise RuntimeError((fail.get('reason'),upstream.errors[:3],upstream.counts,failed_stages(fail)))
                duration=time.monotonic()-t
            finally:
                stopped.set();monitor.join(timeout=3)
            if upstream.errors or r['state']!='awaiting_review' or upstream.counts!={i:2 for i in range(size)}:
                raise RuntimeError((r['state'],upstream.errors,upstream.counts,failed_stages(r)))
            work=Path(r['delivery']);attempts=[a for a in r['attempts'] if a['kind']=='worker']
            if len(attempts)!=size or len({a['result']["session"] for a in attempts})!=size:raise RuntimeError('session collision')
            for a in attempts:
                n=int(a['task'][1:]);out=work/f'out-{n}.txt';res=a['result']
                if a['status']!='done' or out.read_text().strip()!=f'{n}:synthetic' or res.get('files')!=[out.name] or res.get('text')!=f'done-{n}' or len(res.get('routes',[]))!=2:
                    raise RuntimeError(('isolation or metering',a['task'],res))
            if cmd('git','status','--porcelain') or cmd('git','worktree','list','--porcelain').count('worktree ')!=2:
                raise RuntimeError('unexpected change or leaked worktree')
            per_task=sorted((datetime.fromisoformat(a['ended'].replace('Z','+00:00'))-datetime.fromisoformat(a['started'].replace('Z','+00:00'))).total_seconds() for a in attempts)
            result = dict(mode=mode,workspace=workspace,tasks=size,wall_s=round(duration,3),tasks_per_s=round(size/duration,3),p95_task_s=round(per_task[math.ceil(.95*size)-1],3),peak_child_rss_mib=round(max(usage,default=0)/1024,1),peak_mock_requests=upstream.peak,verified=size,requests=sum(upstream.counts.values()),estimated_cost_usd=None)
            if mode == 'shared':
                result['max_stage_ms'] = shared_stages(attempts)
            return result


def failed_stages(run):
    return {a['task']: a.get('result', {}).get('shared_trace') for a in run['attempts']
            if a['kind']=='worker' and a['status']!='done'}


def shared_stages(attempts):
    durations = collections.defaultdict(list)
    for a in attempts:
        trace = a['result']['shared_trace']
        times = trace['offset_us']
        stages = ['acquired', 'admitted', 'hello', 'create_session', 'attached',
                  'set_reasoning_effort', 'send_message', 'first_send', 'turn_done', 'archive_sent', 'returned']
        offsets = [times[k] for k in stages]
        if trace.get('failed_stage') or offsets != sorted(offsets):
            raise RuntimeError(('invalid shared worker trace', a['task'], trace))
        for label, begin, end in [('queue', 'acquired', 'admitted'), ('create', 'create_session', 'attached'),
                                  ('first_send', 'send_message', 'first_send'), ('archive', 'turn_done', 'archive_sent')]:
            durations[label].append(times[end]-times[begin])
    return {label: max(values)/1000 for label,values in durations.items()}


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--bin',type=Path,default=Path(__file__).resolve().parents[1]/'bin/swarmctl')
    p.add_argument('--modes',nargs='+',choices=['independent','shared'],default=['independent','shared'])
    p.add_argument('--workspaces',nargs='+',choices=['git','layerfs'],default=['git'])
    p.add_argument('--sizes',type=int,nargs='+',choices=[2,4,8,16,32],default=[2,4]);p.add_argument('--rounds',type=int,choices=range(1,11),default=3)
    p.add_argument('--replay-only',action='store_true');p.add_argument('--skip-replay',action='store_true')
    a=p.parse_args()
    if 32 in a.sizes and 'layerfs' in a.workspaces:
        p.error('LayerFS host default capacity is 16. Do not exceed it in this suite.')
    if not a.skip_replay:print(json.dumps({'offline_routing':replay()}),flush=True)
    if not a.replay_only:
        for w in a.workspaces:
            for n in a.sizes:
                for i in range(a.rounds):
                    for mode in a.modes:
                        print(json.dumps(dict(round=i+1,**load(a.bin.resolve(strict=True),mode,w,n))),flush=True)
if __name__=='__main__':main()
