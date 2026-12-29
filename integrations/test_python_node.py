"""Exercise the read-only Python peer with a real Go coordinator and local Git."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


def main():
    binary = Path(sys.argv[1]).resolve(strict=True)
    peer = Path(__file__).resolve().parents[1] / 'deploy/swarm-node.py'
    with tempfile.TemporaryDirectory(prefix='swarm-python-') as tmp:
        root = Path(tmp).resolve()
        repo = root / 'sample'
        repo.mkdir()
        env = dict(HOME=tmp, PATH=f'{root}:/usr/bin:/bin', SWARM_HOME=str(root / 'state'),
                   GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL='/dev/null')

        def run(*args, data=None, ok=True):
            out = subprocess.run(args, cwd=repo, input=data, capture_output=True, env=env, timeout=20)
            assert (out.returncode == 0) == ok, out.stderr
            return out.stdout.strip()

        run('git', 'init', '-q')
        run('git', 'remote', 'add', 'origin', 'https://example.invalid/team/sample.git')
        run('git', '-c', 'user.email=test@example.invalid', '-c', 'user.name=Demo',
            'commit', '--allow-empty', '-qm', 'baseline')
        run(binary, 'init', '--project', repo)
        config = root / 'state/config.json'
        cfg = json.loads(config.read_bytes())
        cfg['nodes'] = dict(peer=dict(host='offline', binary='/peer', projects=['sample'], slots=1))
        config.write_text(json.dumps(cfg))
        bindings = {k: cfg[k] for k in ('commander_adapter', 'worker_adapter', 'provider_profile')}
        node = dict(format=cfg['format'], projects=cfg['projects'], actions=dict(head=['git', 'rev-parse', 'HEAD']), **bindings)
        desc = root / 'state/node.json'
        desc.write_text(json.dumps(node))
        shim = root / 'ssh'
        shim.write_text(f'#!{sys.executable}\nimport os,sys\nos.environ["SWARM_HOME"]={str(root / "state")!r}\nassert sys.argv[-3:]==["offline","/peer","node-probe"]\nos.execv(sys.executable,[sys.executable,"-B",{str(peer)!r},"node-probe"])\n')
        shim.chmod(0o700)
        probe = (binary, 'nodes', 'check', 'peer', 'sample')
        report = json.loads(run(*probe))
        assert report['engine'] == 'python-readonly' and not report['candidate_push']
        job = dict(protocol=cfg['format'], version=report['version'], instance=report['instance'],
                   Project='sample', Base=report['base'], Origin=report['origin'], ID='a'*24,
                   Task=dict(action='head'), Timeout=10, **bindings)
        raw = json.dumps(job).encode()
        jobs = root / 'state/node-jobs'
        for change in [dict(protocol='swarm/5'), dict(version='4.0.0-alpha.6'), dict(worker_adapter='other'),
                       dict(model_policy='b'*64), dict(Task=dict(action='jcode'))]:
            run(sys.executable, peer, 'node-exec', data=json.dumps(job | change).encode(), ok=False)
            assert not jobs.exists()
        result = json.loads(run(sys.executable, peer, 'node-exec', data=raw))
        assert result['Result']['passed'] and result['Result']['text'] == report['base']
        assert json.loads(run(sys.executable, peer, 'node-receipt', data=raw)) == result
        desc.write_text(json.dumps(node | dict(provider_profile='other')))
        run(*probe, ok=False)
        run(sys.executable, peer, 'node-receipt', data=raw, ok=False)
        assert not run('git', 'status', '--porcelain')
        cfg['nodes']['peer']['model_access'] = 'direct'
        cfg['providers'] = dict(controller='https://api.deepseek.com/v1', controller_model='deepseek/demo',
                                worker='https://api.deepseek.com/v1', worker_model='deepseek/worker',
                                controller_protocol='responses', worker_protocol='chat/completions')
        config.write_text(json.dumps(cfg))
        flags = ['--controller-key-env', 'DEEPSEEK_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY']
        env['DEEPSEEK_API_KEY'] = 'local-demo-marker'
        shim.write_text(f'''#!{sys.executable}
import os, sys
assert not any(k.endswith('_API_KEY') or k.startswith('SWARM_') and k.endswith('_KEY') for k in os.environ)
assert sys.argv[-3:] == ['offline', '/peer', 'node-probe']
os.environ.update(SWARM_HOME={str(root / 'state')!r}, DEEPSEEK_API_KEY='peer-demo-marker')
os.execv({str(binary)!r}, [{str(binary)!r}, 'node-probe', *{flags!r}])
''')
        with_sources = (binary, 'nodes', *flags, 'check', 'peer', 'sample', '--models')
        before = {p.relative_to(jobs) for p in jobs.rglob('*')}
        run(*with_sources, ok=False)
        (root / 'jcode').symlink_to('/usr/bin/false')
        result = json.loads(run(*with_sources))
        assert result['engine'] == 'go' and result['worker_channel'] == 'worker/4' and result['model_access'] == 'direct'
        assert result['model_policy'] == json.loads(run(binary, 'route-check', *flags))['routing']['policy_fingerprint']
        env.pop('DEEPSEEK_API_KEY')
        env.update(SWARM_CONTROLLER_KEY='other', SWARM_WORKER_KEY='other')
        run(*with_sources, ok=False)
        run(binary, 'nodes', *flags, ok=False)
        run(binary, 'nodes', *flags, 'check', 'peer', 'sample', ok=False)
        assert not run('git', 'status', '--porcelain') and before == {p.relative_to(jobs) for p in jobs.rglob('*')}
        print('PASS: Go peer key selection, Python read-only job, receipt, binding drift and model denial')


if __name__ == '__main__':
    main()
