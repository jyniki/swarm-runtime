"""First connection on a new, synthetic repository with no model credentials."""
import http.client
import json
from pathlib import Path
import select
import socket
import subprocess
import sys
import tempfile

from fixture import binary, fixture_env


def verify_setup(exe):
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
        assert view['protocol'] == 'swarm/4' and view['control'] is False and not view['check']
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
        for args, write in [(setup, False), (control, True)]:
            target = state.parent / ('control' if write else 'reader')
            session = dict(env, SWARM_HOME=str(target))
            plan = json.loads(run(*args, environment=session))
            assert plan['base'] == run('git', 'rev-parse', 'HEAD').decode().strip()
            launch = [*args, '--confirm', plan['fingerprint']]
            with subprocess.Popen(launch, cwd=repo, env=session, stdout=subprocess.PIPE) as service:
                try:
                    assert select.select([service.stdout], [], [], 12)[0]
                    reply = json.loads(service.stdout.readline())
                    descriptor = target/'studio.json'
                    data = json.loads(descriptor.read_text())
                    assert data['token'] not in str(reply) and (target/'api.token').read_text() not in str(reply)
                    assert reply == dict(instance=data['instance'], protocol='swarm/4', address=data['address'],
                                         fingerprint=plan['fingerprint'])
                    assert data['address'].startswith('127.0.0.1:') and not data['address'].endswith(':0')
                    assert descriptor.stat().st_mode & 0o777 == 0o600
                    config = json.loads((target/'config.json').read_text())
                    assert config['require_checks'] and not config['roots'] and not config['nodes']
                    assert config['checks'] == ({'go-test': ['go','test','./...']} if write else {})
                    assert config.get('project_checks', {}) == ({'demo':['go-test']} if write else {})
                    client = http.client.HTTPConnection(data['address'], timeout=5)
                    try:
                        for path, expected in [('projects', [dict(id='demo', base=plan['base'], control=write)]), ('runs',[])]:
                            client.request('GET', '/v1/'+path, headers={'X-Swarm-Protocol': 'swarm/4',
                                'X-Swarm-Instance': data['instance'], 'Authorization': 'Bearer '+data['token']})
                            res = client.getresponse()
                            assert res.status == 200 and json.loads(res.read()) == expected
                    finally:
                        client.close()
                    before = descriptor.read_bytes()
                    run(*launch, ok=False, environment=session)
                    assert before == descriptor.read_bytes()
                finally:
                    service.terminate()
                    service.wait(timeout=10)
            run(exe, 'coordinator', 'status', environment=session)
        assert not run('git', 'status', '--porcelain')
        print('PASS: Studio fresh instance, explicit control, drift/occupied port refusal, no dispatch or overwrite')


if __name__ == '__main__':
    verify_setup(binary(sys.argv[1]))
