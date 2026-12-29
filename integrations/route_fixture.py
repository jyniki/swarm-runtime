"""Synthetic native providers and disposable agent environments."""
import contextlib
import http.server
import json
import os
from pathlib import Path
import shlex
import socket
import subprocess
import sys
import tempfile
import threading
import time
import uuid

ROLES = ('controller', 'worker')
LIMITS = {'insufficient_quota': 'quota_exhausted', 'rate_limit_exceeded': 'rate_limited', 'unspecified': 'limit_unspecified'}
KEYS = {f'SWARM_{role.upper()}_KEY': f'PRIVATE_SENTINEL_{role}' for role in ROLES}
TARGETS = ('low', 'medium', 'high', 'max')
DEEPSEEK = ('low', 'high', 'high', 'max')
COMPATIBLE = ('low', 'medium', 'high', 'xhigh')
MODELS = {
    "controller": "openai/gpt-6.3-astra",
    "worker": "deepseek/deepseek-flash",
}


def endpoints(url, models=MODELS):
    if url == '':
        return dict.fromkeys((role + suffix for role in ROLES for suffix in ('', '_model', '_protocol')), '')
    return dict.fromkeys(ROLES, url) | {
        'controller_model': models['controller'],
        'worker_model': models['worker'],
        'controller_protocol': 'responses',
        'worker_protocol': 'chat/completions',
    }


class Provider(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, data):
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        if self.server.effective is not None:
            self.send_header('Swarm-Effective-Effort', self.server.effective)
        self.end_headers()
        self.wfile.write(json.dumps(data).encode())

    def do_GET(self):
        self.server.records.append(("GET", None))
        self.send_error(405)

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        model = body.get('model')
        role = {'/v1/responses': 'controller', '/v1/chat/completions': 'worker'}.get(self.path)
        effort = body.get('reasoning_effort') if role == 'worker' else body.get('reasoning', {}).get('effort')
        if (not role or self.headers.get('Authorization') != 'Bearer ' + KEYS[f'SWARM_{role.upper()}_KEY']
                or model != self.server.models[role].split('/', 1)[1]
                or ('reasoning' if role == 'worker' else 'reasoning_effort') in body):
            self.server.records.append(('invalid', None))
            self.send_error(400)
            return
        self.server.records.append((model, effort))
        if self.server.fault in LIMITS or self.server.fault == 'unsupported':
            error = dict(code=self.server.fault, message='PRIVATE_SENTINEL')
            status = 429
            if self.server.fault == 'unsupported':
                status = 400 if role == 'controller' else 422
                error.update(code='unsupported_parameter', param='reasoning.effort' if role == 'controller' else 'reasoning_effort')
            self.send_response(status)
            self.send_header('Content-Type', 'application/json')
            self.end_headers()
            self.wfile.write(json.dumps({'error': error}).encode())
            return
        answer = 'ok'
        fields = dict(id='local-'+uuid.uuid4().hex, model=model)
        if self.server.reported:
            if role == 'controller':
                fields['reasoning'] = dict(effort=self.server.reported)
            else:
                fields['reasoning_effort'] = self.server.reported
        if self.server.tokens is not None:
            key = 'output_tokens_details' if role == 'controller' else 'completion_tokens_details'
            fields['usage'] = {'total_tokens': 100, key: {'reasoning_tokens': self.server.tokens}}
        if self.path == '/v1/responses':
            message = dict(type='message', role='assistant', content=[dict(type='output_text', text=answer)])
            self.reply(dict(**fields, object='response', status='completed', output=[message]))
        else:
            choice = dict(index=0, message=dict(role='assistant', content=answer), finish_reason='stop')
            self.reply(dict(**fields, object='chat.completion', created=int(time.time()), choices=[choice]))


class Loopback(http.server.ThreadingHTTPServer):
    request_queue_size = 128

    def __init__(self, handler):
        super().__init__(('127.0.0.1', 0), handler)
        self.fault = None
        self.effective = self.reported = self.tokens = None
        self.models = MODELS
        self.records = []
        self.url = f'http://127.0.0.1:{self.server_port}/v1'
        threading.Thread(target=self.serve_forever, kwargs={'poll_interval': .03}, daemon=True).start()

    def __exit__(self, *args):
        self.shutdown()
        super().__exit__(*args)


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1',0));return sock.getsockname()[1]


def env_for(root):
    return dict(PATH=os.environ['PATH'],HOME=str(root),JCODE_HOME=str(root/'jcode'),JCODE_NO_TELEMETRY='1',
                XDG_CONFIG_HOME=str(root/'cfg'),SWARM_HOME=str(root/'state'),SWARM_ADDR=f'127.0.0.1:{port()}',
                **KEYS,GIT_CONFIG_GLOBAL='/dev/null',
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


CLIENT = '''
import http.client, json, os, pathlib, re, sys
role = sys.argv[1]
root = pathlib.Path(__file__).parent
controller = role == 'controller'
config = pathlib.Path(os.environ['HOME'])/'config.toml'
addr = re.search(r'base_url\\s*=\\s*"http://([^/]+)/v1"', config.read_text()).group(1)
conn = http.client.HTTPConnection(addr, timeout=8)
model = sys.argv[sys.argv.index('--model')+1]
assert model == sys.argv[2]
assert all('SWARM_'+part+'_KEY' not in os.environ for part in ('CONTROLLER','WORKER'))
body = dict(model=model, stream=False)
if controller:
    body.update(input=[dict(role='user', content=[dict(type='input_text', text='Check fixture')])], reasoning={'effort':'low'})
else:
    body.update(messages=[dict(role='user', content='Check fixture')], reasoning_effort='high')
conn.request('POST','/v1/responses' if controller else '/v1/chat/completions',json.dumps(body),
             {'Authorization':'Bearer '+os.environ['SWARM_PROXY'], 'Content-Type':'application/json'})
response = conn.getresponse()
response.read()
(root/'status').write_text(str(response.status))
conn.close()
if response.status != 200:
    sys.exit(1)
if controller:
    pathlib.Path(sys.argv[sys.argv.index('--output-last-message')+1]).write_text(json.dumps(dict(accepted=True, reason='fixture', tasks=[dict(id='inspect', goal='read only', write=[], depends=[], action='jcode', node='auto', acceptance='ok')], selections={})))
else:
    print(json.dumps(dict(type='done', text='ok', session_id='demo')))
'''


TASKS = {
    'bounded': ('inspect', ''),
    'acceptance': ('inspect', 'match fixture'),
    'complex_goal': ('界' * 512, ''),
    'wide_scope': ('界' * 4096, ''),
}
CONFIRMATIONS = {'acceptance': 'low', 'confirmed': 'high'}
SOURCES = {'bounded': 'observed', 'acceptance': 'conflict', 'complex_goal': 'reported', 'wide_scope': 'sent',
           'confirmed': 'confirmed', 'unsupported': 'unsupported'}
REPLAY_CASES = [(role, case) for role in ROLES for case in (*TASKS, 'confirmed', 'unsupported', *LIMITS)
                if (role, case) != ('controller', 'bounded')]


def replay_passed(report):
    rows = report['offline_routing']
    return (report['passed'] is True and report['failures'] == []
            and [(r.get('role'), r.get('case')) for r in rows] == REPLAY_CASES
            and len({r.get('run') for r in rows}) == len(rows)
            and all(r.get('run') and r.get('passed') is True and type(r.get('calls')) is int
                    and r.get('effective') == CONFIRMATIONS.get(r['case'], 'unknown')
                    and r.get('evidence_source') == SOURCES.get(r['case'], 'sent')
                    and r.get('effort_issue') == ('unsupported' if r['case'] == 'unsupported' else 'none')
                    and r['calls'] == 1 and type(r.get('requests')) is int and r['requests'] == 1 for r in rows))


def replay(exe, *, models=MODELS):
    rows, failures = [], []
    with tempfile.TemporaryDirectory(prefix='swarm-replay-') as tmp, Loopback(Provider) as server:
        root = Path(tmp).resolve()
        repo = root/'demo'
        repo.mkdir()
        env = env_for(root)
        tools_env = {name: value for name, value in env.items() if name not in KEYS}
        (root/'client.py').write_text(CLIENT)
        for name, role in [('codex','controller'), ('jcode','worker')]:
            script = root/name
            script.write_text('#!/bin/sh\nexec ' + shlex.join([sys.executable, '-I', '-B', str(root/'client.py'), role, models[role]]) + ' "$@"\n')
            script.chmod(0o700)
        env['PATH'] = str(root) + os.pathsep + env['PATH']

        def cmd(*args, raw=None):
            return command(list(args), env if args[1] == "route-check" else tools_env, repo, raw)

        cmd('git', 'init', '-q')
        cmd('git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid', 'commit', '-qm', 'fixture', '--allow-empty')
        cmd(exe, 'init', '--project', repo)
        config = root/'state/config.json'
        cfg = json.loads(config.read_text())
        server.models = models
        cfg.update(workspace='git', worktrees=str(root/'trees'), providers=endpoints(server.url, models),
                   checks={'verify': ['git', 'diff', '--exit-code', 'HEAD']})
        config.write_text(json.dumps(cfg))
        policy = json.loads(cmd(exe, 'route-check'))['routing']
        if server.records or policy['provider_version'] != 'native/7' or policy['classifier'] != 'swarm/task-v2':
            raise RuntimeError('unexpected route probe')
        with service([exe, 'serve'], env, root, env['SWARM_ADDR']):
            for role, case in REPLAY_CASES:
                server.records.clear()
                server.effective = CONFIRMATIONS.get(case)
                server.reported = {'acceptance': 'medium', 'complex_goal': 'high'}.get(case)
                server.tokens = {'bounded': 1, 'complex_goal': 7, 'wide_scope': 0}.get(case)
                source = SOURCES.get(case, 'sent')
                issue = 'unsupported' if case == 'unsupported' else 'none'
                server.fault = case if case in LIMITS or case == 'unsupported' else None
                status = root/'status'
                status.unlink(missing_ok=True)
                reason = 'complex_goal' if case == 'confirmed' else case if case in TASKS else 'acceptance'
                goal, acceptance = TASKS[reason]
                request = dict(project='demo', goal=goal, acceptance=acceptance, mode='local', commander='codex',
                               policy={'autonomy': 'L1'}, checks=['verify'])
                if role == 'worker':
                    request = dict(project='demo', goal='manual', mode='local', commander='manual',
                                   tasks=[dict(id='sample', goal=goal, acceptance=acceptance)])
                key = f'replay-{role}-{case}'
                response = cmd(exe, 'submit', '-', '--key', key, raw=json.dumps(request))
                rid = json.loads(response)['id']
                deadline = time.monotonic() + 12
                while time.monotonic() < deadline:
                    run = json.loads(cmd(exe, 'inspect', rid))
                    if run['state'] in ('ready','blocked','cancelled','waiting','awaiting_review','paused'):
                        break
                    time.sleep(.05)
                else:
                    raise TimeoutError('native replay did not settle')
                evidence = json.loads(cmd(exe, 'evidence', rid))
                call, = evidence['calls']
                route, = [row for a in run['attempts'] for row in a['result'].get('routes', [])]
                model = models[role]
                level = list(TASKS).index(reason)
                target = TARGETS[level]
                sent = (DEEPSEEK if model.startswith('deepseek/') else COMPATIBLE)[level]
                expected_status = 429 if case in LIMITS else 200
                if case == 'unsupported':
                    expected_status = 400 if role == 'controller' else 422
                code = int(status.read_text()) if status.is_file() else 0
                ok = (server.records == [(model.split('/', 1)[1], sent)] and run['inference_requests'] == 1
                      and evidence['run_id'] == run['id'] == rid and evidence['state'] == run['state']
                      and code == expected_status == call['http_status'] == route['status']
                      and call['kind'] == route['kind'] == role and call['requested_model'] == route['model'] == model
                      and call['agent'] == route['agent'] == ('codex' if role == 'controller' else 'jcode')
                      and call['protocol'] == route['protocol'] == policy[role]['protocol'] == cfg['providers'][role + '_protocol']
                      and call['provider'] == route['provider'] == model.partition('/')[0]
                      and call['sent_model'] == route['sent_model'] == model
                      and call['policy_fingerprint'] == route['policy_fingerprint'] == policy['policy_fingerprint']
                      and call['effort_reason'] == route['effort_reason'] == reason
                      and call['target_effort'] == route['target_effort'] == target
                      and call['sent_effort'] == route['sent_effort'] == sent
                      and call['mapped_effort'] == route['mapped_effort'] == sent
                      and call['reported_effort'] == route['reported_effort'] == (server.reported or 'unknown')
                      and call['reasoning_tokens'] == route['reasoning_tokens'] == server.tokens
                      and call['effort_issue'] == route['effort_issue'] == issue
                      and call['evidence_source'] == route['evidence_source'] == source
                      and call['effective_effort'] == route['effective_effort'] == (server.effective or 'unknown')
                      and 'PRIVATE_SENTINEL' not in json.dumps([run, evidence]))
                if server.fault:
                    failure = 'effort_unsupported' if case == 'unsupported' else LIMITS[case]
                    attempt, = run['attempts']
                    ok = (ok and run['state'] == 'blocked' and run['blocking_attempt'] == attempt['id']
                          and run['model_failure'] == call['failure'] == route['failure'] == failure
                          and call['served_model'] == route['served_model'] == 'unknown')
                else:
                    ok = (ok and run['state'] == ('waiting' if role == 'controller' else 'awaiting_review')
                          and not call.get('failure') and not route.get('failure')
                          and call['served_model'] == route['served_model'] == model.split('/', 1)[1])
                rows.append(dict(role=role, case=case, passed=ok, run=rid, status=code, calls=len(server.records),
                                 state=run['state'], requests=run['inference_requests'], reason=call['effort_reason'],
                                 target=call['target_effort'], sent=call['sent_effort'], effective=call['effective_effort'],
                                 effort_issue=call['effort_issue'], evidence_source=call['evidence_source']))
                if not ok:
                    failures.append(key)
    return dict(passed=not failures, failures=failures, offline_routing=rows)
