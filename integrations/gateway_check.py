"""Check Magpie's classifier on isolated loopback providers without a project or model account."""
import argparse
import contextlib
import http.client
import http.server
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import tempfile
import threading
import time
import uuid

MODELS = {
    "group/swarm-controller": "openai/gpt-6.3-astra",
    "group/swarm-worker": "deepseek/deepseek-flash",
}


def configure_gateway(cmd, root, upstream_port):
    def mag(*args):
        return cmd("magpie", *args)

    if "no routing groups" not in mag("groups") or not (root / "cfg/magpie").is_dir():
        raise RuntimeError("Magpie isolation check failed")
    for name, model in [
        ("deepseek", "deepseek-flash"),
        ("openai", "gpt-6.3-astra"),
        ("jevgo", "jev-latest"),
    ]:
        mag(
            "provider",
            "add",
            name,
            f"url=http://127.0.0.1:{upstream_port}/v1",
            f"responses=http://127.0.0.1:{upstream_port}/v1",
            "key=synthetic-" + name,
            "list=off",
            "models=" + model,
        )
    mag('provider', 'set', 'openai', 'errors=pass')
    for group, model in MODELS.items():
        name = group.split("/")[1]
        mag("group", "add", name, "models=" + model, "routing=order", "stays=turn")
        mag("group", "set", name, "classifier=jevgo/jev-latest", "effort=auto")


def catalog():
    return {
        "object": "list",
        "data": [
            {"id": name, "object": "model", "reasoning_levels": ["low", "high"]}
            for name in (*MODELS, *MODELS.values())
        ],
    }


class Provider(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, data):
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.end_headers()
        self.wfile.write(json.dumps(data).encode())

    def do_GET(self):
        self.reply(catalog())

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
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


class Loopback(http.server.ThreadingHTTPServer):
    request_queue_size = 128

    def __init__(self, handler, level=None):
        super().__init__(('127.0.0.1', 0), handler)
        self.level = level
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
    model = MODELS[group].split('/')[1]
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
    with tempfile.TemporaryDirectory(prefix='swarm-routing-') as tmp, Loopback(Provider, level) as upstream:
        root = Path(tmp).resolve()
        env = env_for(root)
        def cmd(*args):
            return command(list(args), env, root)
        version = cmd('magpie', '--version').strip()
        if not re.fullmatch(r'magpie [0-9]+\.[0-9]+\.[0-9]+', version):
            raise RuntimeError('unrecognized gateway version')
        configure_gateway(cmd, root, upstream.server_port)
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
    for group in MODELS:
        for level, stream in REPLAY_CASES:
            try:
                row = probe_replay(group, level, stream)
            except (OSError, UnicodeError, RuntimeError, subprocess.SubprocessError, http.client.HTTPException) as exc:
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


def main():
    argparse.ArgumentParser(description=__doc__).parse_args()
    report = replay()
    print(json.dumps(report))
    if not report['passed']:
        raise SystemExit(1)


if __name__ == '__main__':
    main()
