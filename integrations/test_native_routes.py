"""Isolated native provider diagnostics and per-task routing checks."""
import ast
from contextlib import redirect_stdout
import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
from unittest.mock import patch

import managed_live
from fixture import binary
import route_fixture as fixture


def live_preflight(exe):
    with tempfile.TemporaryDirectory() as folder, fixture.Loopback(fixture.Provider) as upstream:
        home = Path(folder).resolve()
        env = dict(HOME=str(home), PATH=str(home), SWARM_HOME=str(home/'unused'),
                   SWARM_CONTROLLER_KEY='PRIVATE_SENTINEL', SWARM_WORKER_KEY='PRIVATE_SENTINEL')
        for tool in ['codex','jcode','git']:
            stub = home/tool
            stub.write_text('#!/bin/sh\n/usr/bin/touch "$HOME/called"\nexit 1\n')
            stub.chmod(0o700)
        source = home/'.config/swarm/providers.json'
        source.parent.mkdir(parents=True)
        config = fixture.endpoints(upstream.url)
        script = Path(__file__).with_name('live.py')

        def invoke(expected, flags=('--preflight',)):
            result = subprocess.run([sys.executable, '-B', script, '--bin', exe, *flags], cwd=home,
                                    env=env, capture_output=True, timeout=12)
            for sentinel in [b'PRIVATE_SENTINEL', upstream.url.encode(), config['worker_model'].encode(), str(home).encode()]:
                assert sentinel not in result.stdout + result.stderr
            report = json.loads(result.stdout)
            assert report['ready'] == (result.returncode == 0) == expected
            assert report['runs'] == report['model_requests'] == 0 and not upstream.records
            assert not any((home/name).exists() for name in ['called','unused','out'])
            return report

        source.write_text(json.dumps(config))
        source.chmod(0o600)
        first = invoke(True)
        assert first['limits']['max_inference_requests'] == 16
        exported = home/'Studio Export'/'providers.json'
        exported.parent.mkdir()
        exported.write_text(json.dumps(dict(config, controller_model='team/another')))
        exported.chmod(0o600)
        selected = invoke(True, ('--preflight', '--providers', exported))
        assert selected['provider_source'] == 'explicit'
        assert first['provider_source'] == 'default'
        assert first['policy_fingerprint'] != selected['policy_fingerprint']
        mismatch = invoke(False, ('--execute', '--output', home/'out', '--providers', exported,
                                  '--expect-policy', first['policy_fingerprint']))
        assert mismatch['policy_matches'] is False
        source.unlink()
        assert selected == invoke(True, ('--preflight', '--providers', exported))
        source.write_text(json.dumps(config))
        source.chmod(0o600)
        exported.unlink()
        assert invoke(False, ('--preflight', '--providers', exported))['providers'] == 'missing'
        exported.symlink_to(source)
        assert invoke(False, ('--preflight', '--providers', exported))['providers'] == 'invalid'
        exported.unlink()
        exported.write_text(json.dumps(dict(config, classifier='PRIVATE_SENTINEL')))
        assert invoke(False, ('--preflight', '--providers', exported))['providers'] == 'invalid'
        assert first == invoke(True)
        env['SWARM_WORKER_KEY'] = 'ANOTHER_SENTINEL'
        assert first == invoke(True)
        source.write_text(json.dumps(dict(config, worker_model='demo/updated')))
        assert first['policy_fingerprint'] != invoke(True)['policy_fingerprint']
        for bad in [dict(config, worker='https://PRIVATE_SENTINEL@example.invalid/v1'),
                    dict(config, worker=upstream.url+'?key=PRIVATE_SENTINEL'), dict(config, worker='http://example.invalid/v1')]:
            source.write_text(json.dumps(bad))
            assert invoke(False, ('--execute', '--output', home/'out'))['providers'] == 'invalid'
        source.write_text(json.dumps(config) + ' ' * 16384)
        assert invoke(False)['providers'] == 'invalid'
        source.write_text(json.dumps(config))
        official = dict(controller='https://api.deepseek.com/v1/', worker='https://api.deepseek.com/v1',
                        controller_model='deepseek/code', worker_model='deepseek/work',
                        controller_protocol='responses', worker_protocol='chat/completions')
        source.write_text(json.dumps(official))
        flags = ('--controller-key-env', 'DEEPSEEK_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY')
        assert invoke(False, ('--preflight', *flags))['missing_keys'] == ['DEEPSEEK_API_KEY']
        env['DEEPSEEK_API_KEY'] = 'PRIVATE_SENTINEL'
        confirmed = invoke(True, ('--preflight', *flags))
        assert confirmed['key_sources'] == dict.fromkeys(('controller', 'worker'), 'DEEPSEEK_API_KEY')
        assert confirmed['policy_fingerprint'] == invoke(True)['policy_fingerprint']
        custom = dict(config, controller_model='lab/planner', worker='https://api.deepseek.com/anthropic',
                      worker_model='deepseek/work', worker_protocol='messages')
        source.write_text(json.dumps(custom))
        selected = invoke(True, ('--preflight', *flags[2:]))
        assert selected['key_sources'] == dict(controller='SWARM_CONTROLLER_KEY', worker='DEEPSEEK_API_KEY')
        assert selected['policy_fingerprint'] != confirmed['policy_fingerprint']
        assert invoke(False, ('--preflight', *flags))['providers'] == 'invalid'
        source.write_text(json.dumps(official | {'worker':upstream.url}))
        assert invoke(False, ('--execute', '--output', home/'out', *flags,
                              '--expect-policy', confirmed['policy_fingerprint']))['providers'] == 'invalid'
        source.write_text(json.dumps(config))
        source.chmod(0o620)
        assert invoke(False)['providers'] == 'invalid'
        print('PASS: live preflight, isolated config, no tool launch or provider requests, drift and redaction')


def native_sources(exe):
    with tempfile.TemporaryDirectory(prefix='native-sources-') as folder, fixture.Loopback(fixture.Provider) as upstream:
        root = Path(folder).resolve()
        env = dict(PATH=str(root), HOME=str(root), SWARM_HOME=str(root/'state'),
                   OPENAI_API_KEY='PRIVATE_PLAN', DEEPSEEK_API_KEY='PRIVATE_WORK')
        fixture.command([exe, 'init'], env, root)
        path = root/'state/config.json'
        cfg = json.loads(path.read_bytes())
        cfg['providers'] = dict(controller='https://api.openai.com/v1/', controller_model='openai/code',
                                worker='https://api.deepseek.com/v1', worker_model='deepseek/work',
                                controller_protocol='responses', worker_protocol='chat/completions')
        flags = ['--controller-key-env', 'OPENAI_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY']

        def invoke(action, args, success=False):
            path.write_text(json.dumps(cfg))
            before = path.read_bytes()
            proc = subprocess.run([exe, action, *args], env=env, cwd=root, capture_output=True, timeout=6)
            assert b'PRIVATE_' not in proc.stdout + proc.stderr and not upstream.records
            assert path.read_bytes() == before and (proc.returncode == 0) == success, (action, proc.returncode)
            return json.loads(proc.stdout) if proc.stdout else {}

        assert not invoke('route-check', [])['route_available']
        plan = invoke('calibrate', flags + ['worker'], True)
        assert plan['source'] == 'local' and [c['mapped_effort'] for c in plan['checks']] == ['low', 'high', 'max']
        assert all(c['status'] == 'untested' for c in plan['checks'])
        invoke('calibrate', ['worker', '--yes'])
        first = invoke('route-check', flags, True)
        assert first['route_available'] and invoke('doctor', flags)['route_available']
        env.update(SWARM_CONTROLLER_KEY='unused-selector', SWARM_WORKER_KEY='unused-selector')
        assert invoke('route-check', [], True)['routing'] == first['routing']
        for bad in [['--worker-key-env', 'PRIVATE_BAD'], ['--controller-key-env'], flags + flags,
                    ['--controller-key-env', 'SWARM_WORKER_KEY'], ['--worker-key-env', '']]:
            for action in ('route-check', 'doctor', 'serve', 'nodes', 'node-probe', 'node-worker'):
                invoke(action, bad)
        env.pop('DEEPSEEK_API_KEY')
        assert invoke('route-check', flags)['route_checks'][1]['code'] == 'missing_key'
        invoke('serve', flags)
        env['DEEPSEEK_API_KEY'] = 'eyJPRIVATE_WRONG'
        assert invoke('route-check', flags)['route_checks'][1]['code'] == 'invalid_key'
        env['DEEPSEEK_API_KEY'] = 'PRIVATE_WORK'
        cfg['providers'].update(worker='https://api.deepseek.com/anthropic', worker_protocol='messages')
        assert invoke('route-check', flags, True)['routing']['worker']['protocol'] == 'messages'
        cfg['providers'].update(worker=upstream.url.removesuffix('/v1') + '/anthropic')
        assert invoke('route-check', flags)['route_checks'][1]['code'] == 'invalid_key'
        cfg['providers'].update(worker_protocol='chat/completions')
        for endpoint, model in [(upstream.url, 'deepseek/work'), ('https://api.deepseek.com.invalid/v1', 'deepseek/work'),
                                ('https://api.deepseek.com/v1', 'openai/work')]:
            cfg['providers'].update(worker=endpoint, worker_model=model)
            denial = invoke('route-check', flags)
            assert denial['route_checks'][1]['code'] == 'invalid_key' and 'key source' in denial['route_error']
            invoke('serve', flags)
        cfg['providers'].update(worker='https://api.openai.com/v1', worker_model='openai/work')
        flags[-1] = 'OPENAI_API_KEY'
        invoke('route-check', flags, True)
        print('PASS: explicit native key selection, shared source, no fallback, mismatch stopped before startup')


def managed_restart(exe):
    digest = hashlib.sha256(exe.read_bytes()).hexdigest()
    args = ['--host', 'demo', '--release', 'abc1234', '--node-version', 'v26.15.0', '--peer-sha256', digest,
            '--restart-at-approval', '--controller-key-env', 'DEEPSEEK_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY']
    with redirect_stdout(io.StringIO()), patch.object(subprocess, 'check_output', return_value='{}') as ssh:
        managed_live.main(args)
    params = ast.literal_eval(ssh.call_args.kwargs['input'].splitlines()[0].split('=', 1)[1])
    with tempfile.TemporaryDirectory(prefix='managed-diagnostics-') as folder:
        home = Path(folder).resolve()
        tools = home/'.local/bin'
        tools.mkdir(parents=True)
        for name in ('node', 'jcode', 'codex'):
            stub = tools/name
            stub.write_text('#!/bin/sh\necho PRIVATE_TOOL >&2\nexit 1\n')
            stub.chmod(0o700)
        config = home/'.config/swarm/providers.json'
        config.parent.mkdir(parents=True)
        for scenario, key in [('missing', ''), ('invalid', 'placeholder'), ('valid', 'PRIVATE_VALID'),
                              ('changed', 'PRIVATE_VALID')]:
            expected = 'missing' if scenario == 'changed' else scenario
            if scenario == 'changed':
                for name in ('node', 'jcode', 'codex'):
                    (tools/name).write_text('#!/bin/sh\necho v26.15.0\n')
                (tools/'jcode').write_text('#!/bin/sh\nmv "$HOME/.config/swarm/providers.json" "$HOME/saved"\necho demo\n')
            if expected == 'invalid':
                config.write_text('{"url":"PRIVATE_URL"}')
            if expected == 'valid':
                config.write_text(json.dumps(dict(controller='https://api.deepseek.com/v1', worker='https://api.deepseek.com/v1',
                                                   controller_model='deepseek/code', worker_model='deepseek/work',
                                                   controller_protocol='responses', worker_protocol='chat/completions')))
                config.chmod(0o600)
            root = home/'service'
            root.mkdir(mode=0o700)
            harness = root/'harness.py'
            harness.write_text(managed_live.service_program(home, params[4], params[-2], 35, params[5], params[-3]))
            with subprocess.Popen([sys.executable, '-I', '-B', harness, exe, digest], cwd=root,
                                  env=dict(DEEPSEEK_API_KEY=key), stdout=subprocess.PIPE, stderr=subprocess.PIPE) as service:
                try:
                    marker = root/'blocked.json'
                    managed_live.wait_for(lambda: marker.exists() or service.poll() is not None, 10)
                    assert marker.exists() and not (root/'ready.json').exists() and not (root/'state').exists()
                    report = json.loads(marker.read_text())
                    assert report['providers'] == expected and report['ready'] is False
                    assert report['missing_keys'] == ([] if key else ['DEEPSEEK_API_KEY'])
                    assert report['invalid_keys'] == (['DEEPSEEK_API_KEY'] if key == 'placeholder' else [])
                    errors = {} if scenario == 'changed' else dict.fromkeys(('node','jcode','codex'), 'unavailable')
                    assert report['tool_errors'] == errors
                    assert report['runs'] == report['generation_requests'] == 0
                    assert 'PRIVATE_' not in marker.read_text() and str(home) not in marker.read_text()
                finally:
                    if root.exists():
                        (root/'stop').touch()
                    stdout, stderr = service.communicate(timeout=10)
                assert not stdout and not stderr and service.returncode == 0 and not root.exists()
    with tempfile.TemporaryDirectory(prefix='native-managed-') as folder:
        home = Path(folder).resolve()
        root = home/'service'
        root.mkdir(mode=0o700)
        config = home/'.config/swarm/providers.json'
        config.parent.mkdir(parents=True)
        config.write_text(json.dumps(dict(controller='https://api.deepseek.com/v1', worker='https://api.deepseek.com/v1',
                                          controller_model='deepseek/code', worker_model='deepseek/work',
                                          controller_protocol='responses', worker_protocol='chat/completions')))
        config.chmod(0o600)
        tools = home/'.local/bin'
        tools.mkdir(parents=True)
        for tool in ['node', 'codex', 'jcode']:
            stub = tools/tool
            stub.write_text('#!/bin/sh\n[ "$1" = --version ] && [ -z "$DEEPSEEK_API_KEY$OPENAI_API_KEY" ] || exit 1\necho v26.15.0\n')
            stub.chmod(0o700)
        harness = root/'harness.py'
        harness.write_text(managed_live.service_program(home, params[4], params[-2], 35, params[5], params[-3]))
        env = dict(DEEPSEEK_API_KEY='PRIVATE_PEER', OPENAI_API_KEY='PRIVATE_UNUSED')
        with subprocess.Popen([sys.executable, '-I', '-B', harness, exe, digest], cwd=root, env=env) as service:
            try:
                marker = root/'ready.json'
                managed_live.wait_for(lambda: marker.exists() or service.poll() is not None, 15)
                assert service.poll() is None and 'PRIVATE_' not in marker.read_text()
                ready = json.loads(marker.read_text())
                assert ready['key_sources'] == dict.fromkeys(('controller', 'worker'), 'DEEPSEEK_API_KEY')
                assert ready['sha256'] == digest and ready['policy']['provider_version'] == 'native/8'
                assert managed_live.client(root, exe, ready)[0]('list') in (None, [])
                _, restored = managed_live.restart_coordinator(root, exe, ready)
                assert restored('list') in (None, [])
            finally:
                if root.exists():
                    (root/'stop').touch()
        assert service.returncode == 0 and not root.exists()
    print('PASS: generated service startup and cold restart, host-local key, empty queue, cleanup')


def check(exe):
    with tempfile.TemporaryDirectory(prefix='native-routes-') as temp, fixture.Loopback(fixture.Provider) as upstream:
        root = Path(temp).resolve()
        env = fixture.env_for(root)
        env['PATH'] = str(root)
        fixture.command([exe, 'init'], env, root)
        path = root/'state/config.json'
        cfg = json.loads(path.read_bytes())
        assert cfg['provider_profile'] == 'native' and cfg['providers'] == fixture.endpoints('')

        def probe(expected, environment=env):
            path.write_text(json.dumps(cfg))
            result = subprocess.run([exe, 'route-check'], cwd=root, env=environment, capture_output=True, timeout=8)
            assert b'PRIVATE_SENTINEL' not in result.stdout + result.stderr
            report = json.loads(result.stdout)
            assert report['route_available'] == (result.returncode == 0) == (not expected)
            assert [row['stage'] for row in report['route_checks']] == list(fixture.ROLES)
            assert {row['stage']:row['code'] for row in report['route_checks'] if row['code'] != 'ok'} == expected
            assert not upstream.records
            return report['routing']

        empty = probe(dict.fromkeys(fixture.ROLES, 'missing_endpoint'))
        assert all(empty[role]['protocol'] == 'unknown' for role in fixture.ROLES)
        cfg['providers'] = fixture.endpoints(upstream.url)
        route = probe({})
        assert route['provider_version'] == 'native/8' and route['policy_fingerprint']
        assert route['classifier'] == 'swarm/task-v3' and 'classifier_configured' not in route
        assert fixture.ROLES == ('controller', 'worker')
        for model, levels in [('deepseek/deepseek-v4-pro', ['low', 'high', 'max']),
                              ('openai/gpt-6.3-astra', ['low', 'medium', 'high', 'xhigh']),
                              ('vendor/nested/agent', ['low', 'medium', 'high', 'xhigh'])]:
            cfg['providers'].update(controller_model=model, worker_model=model)
            fingerprints = set()
            for worker_protocol in ('chat/completions', 'responses'):
                cfg['providers']['worker_protocol'] = worker_protocol
                policy = probe({})
                assert policy['policy_fingerprint'] not in fingerprints
                fingerprints.add(policy['policy_fingerprint'])
                for role, agent, protocol in [('controller', 'codex', 'responses'), ('worker', 'jcode', worker_protocol)]:
                    assert policy[role] == dict(agent=agent, provider=model.partition('/')[0], protocol=protocol,
                                                expected_model=model, reasoning_levels=levels, status='configured')
        cfg['providers'] = fixture.endpoints(upstream.url)
        for role in fixture.ROLES:
            field = role + '_model'
            original = cfg['providers'][field]
            cfg['providers'][field] = 'fixture/changed'
            assert probe({})['policy_fingerprint'] != route['policy_fingerprint']
            cfg['providers'][field] = original
            probe({role: 'missing_key'}, {k:v for k,v in env.items() if k != f'SWARM_{role.upper()}_KEY'})
            for bad in ('http://untrusted.invalid/v1', 'https://PRIVATE_SENTINEL@example.invalid/v1', upstream.url + '?secret=PRIVATE_SENTINEL'):
                cfg['providers'][role] = bad
                probe({role: 'invalid_endpoint'})
            cfg['providers'][role] = upstream.url
        cfg['providers'].update(classifier=upstream.url, classifier_model='fixture/legacy')
        path.write_text(json.dumps(cfg))
        before = path.read_bytes()
        result = subprocess.run([exe, 'route-check'], cwd=root, env=env, capture_output=True, timeout=8)
        assert result.returncode and json.loads(result.stdout)['code'] == 'contract_mismatch'
        assert path.read_bytes() == before and not upstream.records
    for models in (fixture.MODELS, {'controller': 'deepseek/deepseek-v4-pro', 'worker': 'openai/gpt-6.3-astra'}):
        report = fixture.replay(exe, models=models)
        assert fixture.replay_passed(report), report
        for role, status in [('controller', 400), ('worker', 422)]:
            rows = {row['case']: row for row in report['offline_routing'] if row['role'] == role}
            assert rows['unsupported']['status'] == status and rows['unsupported']['effort_issue'] == 'unsupported'
            assert rows['no_report']['reported_effort'] == 'unknown' and rows['no_report']['sent'] == 'high'
            assert rows['acceptance']['verification'] == 'conflict'
            assert rows['wide_scope']['verification'] == 'sent'
    print('PASS: native/8 diagnostics, policy drift, task routing, effort evidence and 400/422/429 handling; one request per generation')


if __name__ == '__main__':
    if not __debug__:
        raise SystemExit('Python assertions required')
    exe = binary(*sys.argv[1:])
    native_sources(exe)
    live_preflight(exe)
    managed_restart(exe)
    check(exe)
