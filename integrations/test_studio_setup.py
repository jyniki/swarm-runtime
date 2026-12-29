"""First connection on a new, synthetic repository with no model credentials."""
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import select
import socket
import subprocess
import sys
import tempfile
import threading
import uuid

from fixture import binary, fixture_env


def verify_setup(exe):
    calls = []
    request_ids = {role: str(uuid.uuid4()) for role in ("controller", "worker", "draft")}
    class Catalog(BaseHTTPRequestHandler):
        def log_message(self, *_): pass
        def do_GET(self):
            assert "X-Client-Request-Id" not in self.headers
            calls.append((self.path, self.headers.get('Authorization') == 'Bearer demo-only'))
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"data":[{"id":"worker-v2"}]}')

        def do_POST(self):
            role = 'draft' if self.headers.get('X-Client-Request-Id') == request_ids['draft'] else (
                'controller' if self.path == '/v1/responses' else 'worker')
            assert self.headers.get_all("X-Client-Request-Id") == [request_ids[role]]
            calls.append((self.path, self.headers.get('Authorization') == 'Bearer demo-only'))
            payload = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
            if self.path == '/v1/responses':
                model = 'worker-v2' if role == 'draft' else 'owner/controller:2'
                assert payload == dict(model=model, input='Reply with exactly OK.', store=False,
                    stream=False, max_output_tokens=64, reasoning=dict(effort='low'))
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps(dict(model=model, status='completed', output=[dict(type='message', role='assistant',
                    content=[dict(type='output_text', text='OK')])])).encode())
            else:
                assert payload == dict(model='worker-v2', messages=[dict(role='user', content='Reply with exactly OK.')],
                    stream=False, max_tokens=64, reasoning_effort='low')
                self.send_response(429)
                self.end_headers()
                self.wfile.write(b'{"error":{"code":"usage_limit_reached","message":"private billing message"}}')

    with ThreadingHTTPServer(('127.0.0.1', 0), Catalog) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            exercise_setup(exe, f'http://127.0.0.1:{server.server_port}/v1', request_ids)
        finally:
            server.shutdown()
            thread.join()
    assert calls == [('/v1/responses', True), ('/v1/models', True), ('/v1/responses', True),
                     ('/v1/chat/completions', True), ('/v1/models', True)]
    print('PASS: each confirmed probe sent one fixed request to the selected route only; no automatic retry')
    print('PASS: explicit model catalog uses running service credentials once; stale boot, read-only and drift refused')


def exercise_setup(exe, endpoint, request_ids):
    with tempfile.TemporaryDirectory(prefix='swarm-setup-') as tmp:
        root = Path(tmp).resolve()
        repo = root / "demo '项目' $(not-a-command)"
        repo.mkdir()
        state = root / 'instances' / 'test'
        env = fixture_env(root, state, 0)

        def run(*args, ok=True, environment=env):
            p = subprocess.run(args, cwd=repo, env=environment, timeout=10, capture_output=True)
            assert (p.returncode == 0) == ok, (args[1:3], p.stderr[:140])
            return p.stdout

        def commit():
            run('git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid',
                'commit', '--allow-empty', '-qm', 'demo')

        run('git', 'init', '-q')
        setup = [exe, 'studio', 'setup', '--project', repo, '--name', 'demo']
        run(*setup, ok=False)
        commit()
        run(*setup, '--control', ok=False)
        run(*setup, '--check', 'go-test', ok=False)
        run(*setup, '--control', '--check', 'sh', ok=False)
        run(*setup, ok=False, environment=dict(env, SWARM_ADDR='0.0.0.0:8741'))
        link = root / 'alias'
        link.symlink_to(repo)
        run(*setup, ok=False, environment=dict(env, SWARM_HOME=str(link / 'state')))
        view = json.loads(run(*setup))
        assert view['protocol'] == 'swarm/6' and view['control'] is False and not view['check']
        assert view['root'] == str(repo) and view['home'] == str(state) and view['project'] == 'demo'
        control = [*setup, '--control', '--check', 'go-test']
        run(*control, '--confirm', view['fingerprint'], ok=False)
        run(*setup, '--confirm', view['fingerprint'], ok=False, environment=dict(env, SWARM_HOME=str(root/'other')))
        with socket.socket() as busy:
            busy.bind(('127.0.0.1', 0))
            occupied = dict(env, SWARM_ADDR='127.0.0.1:' + str(busy.getsockname()[1]))
            pin = json.loads(run(*setup, environment=occupied))['fingerprint']
            run(*setup, '--confirm', pin, ok=False, environment=occupied)
        commit()
        run(*setup, '--confirm', view['fingerprint'], ok=False)
        assert not state.parent.exists() and not (root/'other').exists()
        endpoints = {role: endpoint for role in ('controller', 'worker')}
        flags = [part for name, url in endpoints.items() for part in ('--'+name+'-url', url)]
        run(*control, *flags, ok=False)
        provider_file = root/'providers.json'
        provider_file.write_text(json.dumps(endpoints))
        run(*control, '--providers', provider_file, ok=False)
        models = dict(controller_model='custom/owner/controller:2', worker_model='local/worker-v2')
        flags += [part for name, model in models.items() for part in ('--'+name.replace('_', '-'), model)]
        endpoints.update(models)
        provider_file.write_text(json.dumps(endpoints))
        run(*control, '--providers', provider_file, ok=False)
        run(*control, *flags, ok=False)
        endpoints.update(controller_protocol='responses', worker_protocol='chat/completions')
        flags += ['--controller-protocol', 'responses', '--worker-protocol', 'chat/completions']
        run(*control, *flags[:-2], ok=False)
        run(*control, *flags[:-3], 'chat/completions', *flags[-2:], ok=False)
        run(*control, *flags[:-1], 'unknown', ok=False)
        run(*control, *flags[:-1], 'messages', ok=False)
        draft = [exe, 'studio', 'test-model', 'worker', endpoint, models['worker_model']]
        dry = dict(env, SWARM_WORKER_KEY='demo-only')
        for invalid in ([], ['unknown'], ['messages']):
            assert not run(*draft, *invalid, request_ids['worker'], '--confirm', environment=dry, ok=False)
        receipt = json.loads(run(*draft, 'responses', request_ids['draft'], '--confirm', environment=dry))
        assert receipt == dict(role='worker', protocol='swarm/6', model=models['worker_model'],
                               client_request_id=request_ids['draft'], status='generated')
        provider_file.write_text(json.dumps(dict(endpoints, classifier=endpoint, classifier_model='other/rater')))
        run(*control, '--providers', provider_file, ok=False)
        run(*control, *flags, '--classifier-url', endpoint, '--classifier-model', 'other/rater', ok=False)
        provider_file.write_text(json.dumps(endpoints))
        plan = json.loads(run(*control, '--providers', provider_file))
        assert plan['providers'] == endpoints and plan == json.loads(run(*control, *flags))
        run(*control, *flags[:-5], 'other/replacement', *flags[-4:], '--confirm', plan['fingerprint'], ok=False)
        run(*control, *flags[:-1], 'responses', '--confirm', plan['fingerprint'], ok=False)
        assert not state.exists()
        messages = dict(endpoints, worker=endpoint.removesuffix('/v1') + '/anthropic',
                        worker_model='deepseek/manual', worker_protocol='messages')
        provider_file.write_text(json.dumps(messages))
        session = dict(env, SWARM_HOME=str(state.parent / 'messages'), SWARM_CONTROLLER_KEY='demo-only', SWARM_WORKER_KEY='demo-only')
        args = [*control, '--providers', provider_file]
        preview = json.loads(run(*args, environment=session))
        assert preview['providers'] == messages
        with subprocess.Popen([*args, '--confirm', preview['fingerprint']], cwd=repo, env=session, stdout=subprocess.PIPE) as service:
            try:
                assert select.select([service.stdout], [], [], 12)[0]
                reply = json.loads(service.stdout.readline())
                binding = [reply['instance'], reply['binding'], reply['boot_id']]
                catalog = json.loads(run(exe, 'studio', 'catalog', *binding, environment=session))
                assert catalog['checks'] == [dict(role='controller', model=models['controller_model'], status='not_listed'),
                                             dict(role='worker', model=messages['worker_model'], status='unsupported')]
                run(exe, 'studio', 'stop', *binding, environment=session)
                assert service.wait(timeout=10) == 0
            finally:
                if service.poll() is None:
                    service.terminate()
                service.wait(timeout=10)
        for args, write in [(setup, False), (control + flags, True)]:
            target = state.parent / ('control' if write else 'reader')
            session = dict(env, SWARM_HOME=str(target))
            plan = json.loads(run(*args, environment=session))
            assert plan['base'] == run('git', 'rev-parse', 'HEAD').decode().strip()
            launch = [*args, '--confirm', plan['fingerprint']]
            start_env = dict(session, SWARM_CONTROLLER_KEY='demo-only', SWARM_WORKER_KEY='demo-only')
            with subprocess.Popen(launch, cwd=repo, env=start_env, stdout=subprocess.PIPE) as service:
                try:
                    assert select.select([service.stdout], [], [], 12)[0]
                    reply = json.loads(service.stdout.readline())
                    descriptor = target/'studio.json'
                    data = json.loads(descriptor.read_text())
                    assert data['token'] not in str(reply) and (target/'api.token').read_text() not in str(reply)
                    binding = reply['binding']
                    assert len(binding) == 64 and len(reply['boot_id']) == 24
                    assert reply == dict(instance=data['instance'], protocol='swarm/6', address=data['address'],
                                         fingerprint=plan['fingerprint'], binding=binding, boot_id=reply['boot_id'])
                    assert data['address'].startswith('127.0.0.1:') and not data['address'].endswith(':0')
                    assert descriptor.stat().st_mode & 0o777 == 0o600
                    config = json.loads((target/'config.json').read_text())
                    assert config['require_checks'] and not config['roots'] and not config['nodes']
                    assert config['worktrees'] == str(target/'worktrees')
                    assert config['checks'] == ({'go-test': ['go','test','-json','./...']} if write else {})
                    assert config.get('project_checks', {}) == ({'demo':['go-test']} if write else {})
                    client = http.client.HTTPConnection(data['address'], timeout=5)
                    try:
                        for path, expected in [('projects', [dict(id='demo', base=plan['base'], control=write)]), ('runs',[])]:
                            client.request('GET', '/v1/'+path, headers={'X-Swarm-Protocol': 'swarm/6',
                                'X-Swarm-Instance': data['instance'], 'Authorization': 'Bearer '+data['token']})
                            res = client.getresponse()
                            assert res.status == 200 and json.loads(res.read()) == expected
                    finally:
                        client.close()
                    before = descriptor.read_bytes()
                    run(*launch, ok=False, environment=session)
                    assert before == descriptor.read_bytes()
                    restore = [exe, 'studio', 'restore', data['instance'], binding]
                    stop = [exe, 'studio', 'stop', data['instance'], binding]
                    status = [exe, 'studio', 'status', data['instance'], binding]
                    providers = [exe, 'studio', 'providers', data['instance'], binding]
                    catalog = [exe, 'studio', 'catalog', data['instance'], binding, reply['boot_id']]
                    assert not run(*catalog[:-1], '0'*24, ok=False, environment=session)
                    assert not run(*catalog[:-2], '0'*64, reply['boot_id'], ok=False, environment=session)
                    for role in ('controller', 'worker'):
                        probe = [exe, 'studio', 'test-'+role, *catalog[3:]]
                        assert not run(*probe, '--confirm', ok=False, environment=session)
                        assert not run(*probe, 'bad', '--confirm', ok=False, environment=session)
                        probe.append(request_ids[role])
                        assert not run(*probe, ok=False, environment=session)
                        assert not run(*probe[:-2], '0'*24, request_ids[role], '--confirm', ok=False, environment=session)
                        if write:
                            result = json.loads(run(*probe, '--confirm', environment=session))
                            assert result == dict(protocol='swarm/6', instance=data['instance'], binding=binding,
                                boot_id=reply['boot_id'], client_request_id=request_ids[role], role=role, model=models[role+'_model'],
                                status='generated' if role=='controller' else 'quota_exhausted')
                        else:
                            assert not run(*probe, '--confirm', ok=False, environment=session)
                    if write:
                        rows = [dict(role=role, model=models[role+'_model'], status='listed' if role=='worker' else 'not_listed')
                                for role in ('controller','worker')]
                        assert json.loads(run(*catalog, environment=session)) == dict(protocol='swarm/6', instance=data['instance'],
                            binding=binding, boot_id=reply['boot_id'], checks=rows)
                        expected = dict(instance=data['instance'], binding=binding, providers=endpoints)
                        assert json.loads(run(*providers, environment=session)) == expected
                    else:
                        assert not run(*catalog, ok=False, environment=session)
                        assert not run(*providers, ok=False, environment=session)
                    assert not run(*providers[:-1], '0'*64, ok=False, environment=session)
                    assert json.loads(run(*status, environment=session)) == dict(status='running',boot_id=reply['boot_id'])
                    run('git', 'remote', 'add', 'origin', 'https://example.invalid/drift.git')
                    assert not run(*catalog, ok=False, environment=session)
                    assert not run(*probe, '--confirm', ok=False, environment=session)
                    assert not run(*providers, ok=False, environment=session)
                    assert not run(*status, ok=False, environment=session)
                    run(*stop, reply['boot_id'], ok=False, environment=session)
                    run('git', 'remote', 'remove', 'origin')
                    run(*restore, ok=False, environment=session)
                    run(*stop, 'f'*24, ok=False, environment=session)
                    run(*stop[:4], '0'*64, reply['boot_id'], ok=False, environment=session)
                    assert service.poll() is None
                    ack = json.loads(run(*stop, reply['boot_id'], environment=session))
                    assert ack['status'] == 'stopped' and ack['boot_id'] == reply['boot_id']
                    assert service.wait(timeout=10) == 0
                finally:
                    service.terminate()
                    service.wait(timeout=10)
            run(exe, 'coordinator', 'status', environment=session)
            cfg = target/'config.json'
            original = cfg.read_bytes()
            if write:
                assert json.loads(run(*providers, environment=session)) == expected
            cfg.write_bytes(original + b' ')
            assert not run(*providers, ok=False, environment=session)
            run(*restore, ok=False, environment=session)
            cfg.write_bytes(original)
            with socket.socket() as occupied:
                occupied.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                occupied.bind(('127.0.0.1', int(data['address'].split(':')[1])))
                occupied.listen()
                assert json.loads(run(*status, ok=False, environment=session)) == {'status':'offline'}
                run(*restore, ok=False, environment=session)
                assert not select.select([occupied], [], [], 0)[0]
            with subprocess.Popen(restore, cwd=repo, env=session, stdout=subprocess.PIPE) as restarted:
                try:
                    assert select.select([restarted.stdout], [], [], 12)[0]
                    ready = json.loads(restarted.stdout.readline())
                    assert ready['instance'] == data['instance'] and ready['binding'] == binding
                    assert ready['address'] == data['address'] and ready['boot_id'] != reply['boot_id']
                    run(*stop, reply['boot_id'], ok=False, environment=session)
                    assert json.loads(run(*status, environment=session))['boot_id'] == ready['boot_id']
                    assert json.loads(run(exe, 'list', environment=dict(session, SWARM_ADDR=data['address']))) == []
                    assert descriptor.read_bytes() == before and cfg.read_bytes() == original
                    restarted.kill()
                    restarted.wait(timeout=10)
                finally:
                    if restarted.poll() is None: restarted.terminate()
                    restarted.wait(timeout=10)
            assert json.loads(run(*status, ok=False, environment=session)) == {'status':'offline'}
            with subprocess.Popen(restore, cwd=repo, env=session, stdout=subprocess.PIPE) as recovered:
                try:
                    assert select.select([recovered.stdout], [], [], 12)[0]
                    current = json.loads(recovered.stdout.readline())
                    assert current['boot_id'] != ready['boot_id'] and current['binding'] == binding
                    run(*stop, ready['boot_id'], ok=False, environment=session)
                    run(*stop, current['boot_id'], environment=session)
                    assert recovered.wait(timeout=10) == 0
                finally:
                    if recovered.poll() is None: recovered.terminate()
                    recovered.wait(timeout=10)
            run('git', 'remote', 'add', 'origin', 'https://example.invalid/changed.git')
            run(*restore, ok=False, environment=session)
            run('git', 'remote', 'remove', 'origin')
            commit()
            run(*restore, ok=False, environment=session)
        print('PASS: restored the original instance, refused duplicate and stale stop, busy port, config and Git drift')
        assert not run('git', 'status', '--porcelain')
        print('PASS: Studio fresh instance, explicit control, drift/occupied port refusal, no dispatch or overwrite')


if __name__ == '__main__':
    verify_setup(binary(sys.argv[1]))
