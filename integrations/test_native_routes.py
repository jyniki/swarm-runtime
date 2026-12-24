"""Isolated provider configuration and fail-closed classifier checks."""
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
        assert route['provider_version'] == 'native/1' and route['policy_fingerprint']
        for role in fixture.ROLES:
            probe({role: 'missing_key'}, {k:v for k,v in env.items() if k != f'SWARM_{role.upper()}_KEY'})
            for bad in ('http://untrusted.invalid/v1', 'https://PRIVATE_SENTINEL@example.invalid/v1', upstream.url + '?secret=PRIVATE_SENTINEL'):
                cfg['providers'][role] = bad
                probe({role: 'invalid_endpoint'})
            cfg['providers'][role] = upstream.url
    report = fixture.replay(exe)
    assert report['passed'] and report['offline_routing'], report
    limits = fixture.replay(exe, classifier_limits=True)
    assert limits['passed'] and len(limits['offline_routing']) == 6, limits
    print('PASS: six classifier 429 cases; one classification, no generation, matching inspect and evidence')
    print('PASS: offline native diagnostics, per-provider keys and fail-closed loopback replay')


if __name__ == '__main__':
    check(binary(*sys.argv[1:]))
