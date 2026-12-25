"""Isolated native provider diagnostics and per-task routing checks."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile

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
        source.chmod(0o620)
        assert invoke(False)['providers'] == 'invalid'
        print('PASS: live preflight, isolated config, no tool launch or provider requests, drift and redaction')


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

        probe(dict.fromkeys(fixture.ROLES, 'missing_endpoint'))
        cfg['providers'] = fixture.endpoints(upstream.url)
        route = probe({})
        assert route['provider_version'] == 'native/3' and route['policy_fingerprint']
        assert route['classifier'] == 'swarm/task-v1' and 'classifier_configured' not in route
        assert fixture.ROLES == ('controller', 'worker')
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
    report = fixture.replay(exe)
    assert fixture.replay_passed(report), report
    print('PASS: native/3 diagnostics, policy drift, task routing and 429 handling; one request per generation')


if __name__ == '__main__':
    if not __debug__:
        raise SystemExit('Python assertions required')
    exe = binary(*sys.argv[1:])
    live_preflight(exe)
    check(exe)
