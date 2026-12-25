"""Isolated native provider diagnostics and per-task routing checks."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile

from fixture import binary
import route_fixture as fixture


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
    check(binary(*sys.argv[1:]))
