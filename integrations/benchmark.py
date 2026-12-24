#!/usr/bin/env python3
"""Offline Jcode execution and Magpie replay. Never uses the operator's model endpoint."""
import argparse
import route_fixture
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
import statistics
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
        self.reply(route_fixture.catalog())

    def do_POST(self):
        body=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if self.server.routing:
            self.replay(body);return
        if self.path!='/v1/chat/completions' or body['model'] != 'group/swarm-worker':
            self.send_error(400);return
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
            if body.get('reasoning_effort') not in ('low','medium','high','xhigh'):
                self.server.errors.append('wrong effort');self.send_error(400);return
            time.sleep(.12)
            args=json.dumps(dict(file_path=key,content=f'{n}:synthetic\n',intent='Add demo marker'))
            delta={'role':'assistant','content':f'done-{n}'} if done else {'role':'assistant','tool_calls':[{'index':0,'id':f'call_{n}','type':'function','function':{'name':'write','arguments':args}}]}
            self.send_response(200)
            self.send_header('X-Magpie-Classifier-Status', 'ok')
            self.send_header('Content-Type','text/event-stream')
            self.end_headers()
            for d,reason in [(delta,None),({},'stop' if done else 'tool_calls')]:
                chunk=dict(id=f'fake-{n}-{count}',model=body['model'],created=int(time.time()),object='chat.completion.chunk',choices=[dict(index=0,delta=d,finish_reason=reason)])
                self.wfile.write(('data: '+json.dumps(chunk)+'\n\n').encode())
            self.wfile.write(b'data: [DONE]\n\n')
        finally:
            with self.server.lock:self.server.live-=1

    def replay(self, body):
        model = body.get('model')
        effort = body.get('reasoning_effort') or (body.get('reasoning') or {}).get('effort')
        self.server.records.append((model, effort))
        if self.path not in ('/v1/chat/completions', '/v1/responses'):
            self.send_error(400)
            return
        if model == 'jev-latest' and self.server.level is None:
            self.send_response(503)
            self.send_header('Content-Type', 'application/json')
            self.end_headers()
            self.wfile.write(b'{"error":{"message":"fixture unavailable","type":"server_error"}}')
            return
        answer = str(self.server.level) if model == 'jev-latest' else 'ok'
        fields = dict(id='local-'+uuid.uuid4().hex, model=model)
        if self.path == '/v1/responses':
            message = dict(type='message', role='assistant', content=[dict(type='output_text', text=answer)])
            self.reply(dict(**fields, object='response', status='completed', output=[message]))
        else:
            choice = dict(index=0, message=dict(role='assistant', content=answer), finish_reason='stop')
            self.reply(dict(**fields, object='chat.completion', created=int(time.time()), choices=[choice]))


class Upstream(http.server.ThreadingHTTPServer):
    request_queue_size=128
    def __init__(self, routing=False, level=None):
        super().__init__(('127.0.0.1',0),Fixture)
        self.routing=routing
        self.level = level
        self.live=self.peak=0
        self.counts=collections.Counter();self.errors=[];self.lock=threading.Lock()
        self.records = []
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


TARGETS = ('low', 'medium', 'high', 'xhigh')
REPLAY_REQUEST = 'high'
EFFORTS = ('minimal', *TARGETS, 'max', 'ultra', 'persistent')


CLASSIFIER_FAULTS = {None: 'classifier_503', '': 'classifier_empty', 'not-a-level': 'classifier_invalid',
                     '99': 'classifier_out_of_range'}
REPLAY_CASES = tuple((level, False) for level in range(1, len(TARGETS) + 1)) + tuple(
    (value, stream) for stream in (False, True) for value in CLASSIFIER_FAULTS)


def assess_replay(group, level, calls, status, headers, stream=False):
    model = route_fixture.MODELS[group].split('/')[1]
    generated = [(name, effort) for name, effort in calls if name != 'jev-latest']
    classifiers = len(calls) - len(generated)
    success = [v.strip().lower() in ('ok', 'success', 'succeeded') for header in headers for v in header.split(',')]
    sent = generated[0][1] if len(generated) == 1 else None
    if sent not in EFFORTS:
        sent = 'unknown'
    failure = None
    scenario = CLASSIFIER_FAULTS.get(level, 'control')
    if scenario != 'control':
        if generated:
            failure = 'generation_after_classifier_failure'
        elif not classifiers or not 400 <= status < 600 or any(success):
            failure = 'rejection_unverified'
    elif status != 200 or [name for name, _ in calls] != ['jev-latest', model]:
        failure = 'unexpected_route'
    elif not success:
        failure = 'classification_unverified'
    elif success != [True]:
        failure = 'classification_failed'
    elif sent == 'unknown':
        failure = 'missing_effort'
    return dict(group=group, scenario=scenario, stream=stream, http=status,
                requested=REPLAY_REQUEST, target=TARGETS[level-1] if scenario == 'control' else None, sent=sent,
                model=model if len(generated) == 1 and generated[0][0] == model else 'unknown',
                classifier_calls=classifiers, generation_calls=len(generated), classifier_receipts=len(headers),
                passed=failure is None, failure=failure)


def probe_replay(group, level, stream):
    with tempfile.TemporaryDirectory(prefix='swarm-routing-') as tmp, Upstream(True, level) as upstream:
        root = Path(tmp).resolve()
        env = env_for(root)
        def cmd(*args):
            return command(list(args), env, root)
        version = cmd('magpie', '--version').strip()
        if not re.fullmatch(r'magpie [0-9]+\.[0-9]+\.[0-9]+', version):
            raise RuntimeError('unrecognized gateway version')
        route_fixture.configure_gateway(cmd, root, upstream.server_port)
        task = 'Sort a list of integers'
        if group == 'group/swarm-controller':
            path = '/v1/responses'
            payload = dict(model=group, reasoning=dict(effort=REPLAY_REQUEST), input=[dict(role='user', content=task)])
        else:
            path = '/v1/chat/completions'
            payload = dict(model=group, reasoning_effort=REPLAY_REQUEST, messages=[dict(role='user', content=task)])
        payload['stream'] = stream
        with service(['magpie', 'serve'], env, root, env['MAGPIE_ADDR']):
            with contextlib.closing(http.client.HTTPConnection(env['MAGPIE_ADDR'], timeout=45)) as conn:
                conn.request('POST', path, json.dumps(payload), {'Content-Type': 'application/json'})
                response = conn.getresponse()
                headers = response.headers.get_all('X-Magpie-Classifier-Status') or []
                response.read()
        result = assess_replay(group, level, upstream.records, response.status, headers, stream)
        return dict(result, gateway=version, endpoint=path)


def replay(expected_version=None):
    rows = []
    failures = []
    for group in route_fixture.MODELS:
        for level, stream in REPLAY_CASES:
            try:
                row = probe_replay(group, level, stream)
            except (OSError, RuntimeError, subprocess.SubprocessError, http.client.HTTPException) as exc:
                return dict(models='synthetic', passed=False, offline_routing=rows,
                            failures=[*failures, 'probe_unavailable'], error=type(exc).__name__, group=group)
            rows.append(row)
            if not row['passed'] and row['failure'] not in failures:
                failures.append(row['failure'])
        sent = [row['sent'] for row in rows if row['group'] == group and row['target'] is not None]
        if 'unknown' not in sent:
            levels = [EFFORTS.index(value) for value in sent]
            if levels != sorted(levels) or len(set(levels)) < 2:
                failures.append(group + ':effort_mapping')
    versions = {row['gateway'] for row in rows}
    if len(versions) != 1 or (expected_version is not None and versions != {expected_version}):
        failures.append('gateway_changed')
    return dict(models='synthetic', offline_routing=rows, passed=not failures, failures=failures)


def disk_bytes(root):
    # Account for the seed, Git objects and LayerFS backing store once. Never
    # descend into a mounted projection, even while the daemon is unmounting it.
    seen = set()
    pending = [root]
    size = 0
    while pending:
        try:
            with os.scandir(pending.pop()) as entries:
                for entry in entries:
                    if entry.name == 'mount':
                        continue
                    try:
                        st = entry.stat(follow_symlinks=False)
                    except FileNotFoundError:  # Short-lived Git lock or temporary file.
                        continue
                    key = (st.st_dev, st.st_ino)
                    if key in seen:
                        continue
                    seen.add(key)
                    size += st.st_blocks * 512
                    if entry.is_dir(follow_symlinks=False):
                        pending.append(entry.path)
        except FileNotFoundError:  # Removed worktree during a sample.
            continue
    return size


def sample_resources(pid, root, stop, usage, errors):
    try:
        while not stop.wait(.15):
            listing = subprocess.check_output(['ps', '-axo', 'pid=,ppid=,rss='], text=True, timeout=3)
            links = collections.defaultdict(list)
            for line in listing.splitlines():
                if len(line.split()) != 3:
                    continue
                child, parent, rss = map(int, line.split())
                links[parent].append((child, rss))

            def total(p):
                return sum(v + total(c) for c, v in links[p])

            usage.append((total(pid), disk_bytes(root)))
    except Exception as exc:
        errors.append(exc)


def daemons(root):
    prefix = 'layerfs-daemon --config ' + str(root) + '/state/runs/'
    rows = subprocess.check_output(['ps', '-axo', 'pid=,command='], text=True, timeout=5)
    return {int(row.split(None, 1)[0]): row.split(None, 1)[1] for row in rows.splitlines() if prefix in row}


@contextlib.contextmanager
def isolated_checkout(cleanup):
    root = Path(tempfile.mkdtemp(prefix='swarm-bench-', dir='/tmp')).resolve()
    try:
        yield root
    finally:
        mounts = subprocess.check_output(['mount'], text=True, timeout=5)
        if str(root) in mounts or '/tmp/' + root.name in mounts:
            raise RuntimeError('remaining LayerFS mount; refuse cleanup')
        matches = daemons(root)
        stopped = 0
        for pid, command_line in matches.items():
            if daemons(root).get(pid) == command_line:
                try:
                    os.kill(pid, signal.SIGTERM)
                    stopped += 1
                except ProcessLookupError:
                    pass
        for _ in range(35):
            if not daemons(root):
                break
            time.sleep(.1)
        else:
            raise RuntimeError('test daemon still active')
        shutil.rmtree(root)
        if root.exists():
            raise RuntimeError('temporary checkout still exists')
        cleanup.update(removed=True, mounts_remaining=0, daemons_stopped=stopped, daemons_remaining=0)


def load(exe,mode,workspace,size):
    cleanup = {}
    with isolated_checkout(cleanup) as tmp,Upstream() as upstream:
        root=Path(tmp).resolve();repo=root/'sample';repo.mkdir();env=env_for(root);env['SWARM_JCODE_MODE']=mode
        def cmd(*args,raw=None):return command(list(args),env,repo,raw,timeout=135)
        if workspace=='layerfs':
            layer=shutil.which('layerfs-daemon')
            if layer and Path(layer).resolve().with_name('layerfs').exists():
                env['PATH']=str(Path(layer).resolve().parent)+os.pathsep+env['PATH']
        cmd('git','init','-q');(repo/'seed').write_text('offline fixture\n');cmd('git','add','seed')
        cmd('git','-c','core.hooksPath=/dev/null','-c','commit.gpgsign=false','-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','-qm','demo')
        route_fixture.install(root,env)
        cmd(exe,'init','--project',repo)
        cf=root/'state/config.json';cfg=json.loads(cf.read_text());cfg.update(workspace=workspace,parallel=size,write_slots=size,worktrees=str(root/'trees'),magpie=upstream.url,jcode_tools='write',timeout_seconds=90,max_run_seconds=120,max_inference_requests=size*4)
        cf.write_text(json.dumps(cfg));tasks=[dict(id=f'w{i}',write=[f'out-{i}.txt'],goal=f'WORKER_{i}_ONLY') for i in range(size)]
        with service([exe,'serve'],env,root,env['SWARM_ADDR']) as proc:
            base = disk_bytes(root)
            stopped = threading.Event()
            usage, errors = [], []
            monitor = threading.Thread(target=sample_resources, args=(proc.pid,root,stopped,usage,errors), daemon=True)
            monitor.start()
            try:
                t=time.monotonic();q=dict(goal='offline isolation',project='sample',commander='manual',mode='local',tasks=tasks)
                rid=json.loads(cmd(exe,'submit','-',raw=json.dumps(q)))['id']
                try:r=json.loads(cmd(exe,'wait',rid,'125'))
                except RuntimeError:
                    fail=json.loads(cmd(exe,'inspect',rid))
                    raise RuntimeError((fail.get('reason'),upstream.errors[:3],upstream.counts,failed_stages(fail)))
                duration=time.monotonic()-t
            finally:
                stopped.set();monitor.join(timeout=5)
            if errors or monitor.is_alive() or not usage:
                raise RuntimeError('incomplete resource sampling') from (errors[0] if errors else None)
            disk_peak = max(disk_bytes(root), base, max(sample[1] for sample in usage))
            if upstream.errors or r['state']!='awaiting_review' or upstream.counts!={i:2 for i in range(size)}:
                raise RuntimeError((r['state'],upstream.errors,upstream.counts,failed_stages(r)))
            work=Path(r['delivery']);attempts=[a for a in r['attempts'] if a['kind']=='worker']
            if len(attempts)!=size or len({a['result']["session"] for a in attempts})!=size:raise RuntimeError('session collision')
            if not all(a['result'].get('engine') == workspace and
                       (workspace != 'layerfs' or a['result'].get('checkpoint')) for a in attempts):
                raise RuntimeError('workspace or checkpoint mismatch')
            for a in attempts:
                n=int(a['task'][1:]);out=work/f'out-{n}.txt';res=a['result']
                if a['status']!='done' or out.read_text().strip()!=f'{n}:synthetic' or res.get('files')!=[out.name] or res.get('text')!=f'done-{n}' or len(res.get('routes',[]))!=2:
                    raise RuntimeError(('isolation or metering',a['task'],res))
            if cmd('git','status','--porcelain') or cmd('git','worktree','list','--porcelain').count('worktree ')!=2:
                raise RuntimeError('unexpected change or leaked worktree')
            per_task=sorted((datetime.fromisoformat(a['ended'].replace('Z','+00:00'))-datetime.fromisoformat(a['started'].replace('Z','+00:00'))).total_seconds() for a in attempts)
            result = dict(mode=mode,workspace=workspace,tasks=size,wall_s=round(duration,3),tasks_per_s=round(size/duration,3),p95_task_s=round(per_task[math.ceil(.95*size)-1],3),peak_child_rss_mib=round(max(row[0] for row in usage)/1024,1),peak_mock_requests=upstream.peak,verified=size,requests=sum(upstream.counts.values()),estimated_cost_usd=None)
            result.update(run_id=rid, disk_peak_bytes=disk_peak, disk_growth_bytes=disk_peak-base,
                          resource_samples=len(usage), cleanup=cleanup)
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
                  'send_message', 'first_send', 'turn_done', 'archive_sent', 'archive_ack', 'returned']
        if trace.get('archive') != 'acknowledged' or 'archive_ack' not in times:
            raise RuntimeError(('unconfirmed Jcode archive', a['task'], trace))
        offsets = [times[k] for k in stages]
        if trace.get('failed_stage') or offsets != sorted(offsets):
            raise RuntimeError(('invalid shared worker trace', a['task'], trace))
        for label, begin, end in [('queue', 'acquired', 'admitted'), ('create', 'create_session', 'attached'),
                                  ('first_send', 'send_message', 'first_send'), ('archive', 'turn_done', 'archive_sent'),
                                  ('archive_ack', 'archive_sent', 'archive_ack')]:
            durations[label].append(times[end]-times[begin])
    return {label: max(values)/1000 for label,values in durations.items()}


def sweep(a):
    previous = {}
    active = [(w, mode) for w in a.workspaces for mode in a.modes]
    for n in a.sizes:
        samples = collections.defaultdict(list)
        for i in range(a.rounds):
            for w, mode in active:
                row = load(a.bin.resolve(strict=True), mode, w, n)
                samples[w, mode].append(row['tasks_per_s'])
                print(json.dumps(dict(round=i+1, **row)), flush=True)
        if a.stop_on_plateau:
            next_level = []
            for key in active:
                throughput = statistics.median(samples[key])
                prior = previous.get(key)
                stop = prior is not None and throughput <= prior
                print(json.dumps(dict(workspace=key[0], mode=key[1], tasks=n, median_tasks_per_s=throughput,
                                      previous_tasks_per_s=prior, stop_on_plateau=stop)), flush=True)
                if not stop:
                    next_level.append(key)
                previous[key] = throughput
            active = next_level
            if not active:
                break


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--bin',type=Path,default=Path(__file__).resolve().parents[1]/'bin/swarmctl')
    p.add_argument('--modes',nargs='+',choices=['independent','shared'],default=['independent','shared'])
    p.add_argument('--workspaces',nargs='+',choices=['git','layerfs'],default=['git'])
    p.add_argument('--sizes',type=int,nargs='+',choices=[2,4,8,16,32],default=[2,4]);p.add_argument('--rounds',type=int,choices=range(1,11),default=3)
    flags = p.add_mutually_exclusive_group()
    flags.add_argument('--replay-only', action='store_true', help='Test both isolated Magpie routes, including classifier outages')
    flags.add_argument('--skip-replay', action='store_true', help='Only measure local Jcode capacity')
    p.add_argument('--stop-on-plateau', action='store_true', help='Stop a backend/mode when median throughput no longer increases')
    a=p.parse_args()
    if a.stop_on_plateau and (a.rounds < 3 or a.sizes != [2,4,8,16,32][:len(a.sizes)] or
                              len(set(a.modes)) != len(a.modes) or len(set(a.workspaces)) != len(a.workspaces)):
        p.error('Require at least three rounds, unique modes and workspaces, and consecutive sizes starting at 2')
    if 32 in a.sizes and 'layerfs' in a.workspaces:
        p.error('LayerFS host default capacity is 16. Do not exceed it in this suite.')
    if not a.skip_replay:
        report = replay()
        print(json.dumps(report), flush=True)
        if not report['passed']:
            raise SystemExit(1)
    if not a.replay_only:
        sweep(a)
if __name__=='__main__':main()
