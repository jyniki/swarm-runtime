#!/usr/bin/env python3
"""Install a standalone disposable-data demo, never change any Orca setting."""
from pathlib import Path
import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile


VERSION = '4.0.0-alpha.7'
PROTOCOL = 'swarm/6'
POLICY = 'native/5'
BINDINGS = {'controller': dict(agent='codex', protocol='responses'), 'worker': dict(agent='jcode', protocol='chat/completions')}
MISMATCH = 'Runtime does not expose the current Orca Demo contract'


def check_contract(binary, repo, env, cfg):
    if (cfg.get('format') != PROTOCOL or cfg.get('provider_profile') != 'native' or
            cfg.get('commander_adapter') != 'codex' or cfg.get('worker_adapter') != 'jcode'):
        raise SystemExit(MISMATCH)
    result = subprocess.run([binary, 'route-check'], cwd=repo, env=env, capture_output=True, timeout=10)
    try:
        report = json.loads(result.stdout)
        routing = report['routing']
        checks = [(step['stage'], step['code']) for step in report['route_checks']]
        if (result.returncode != 1 or report['code'] != 'unavailable' or
                checks != [(role, 'missing_endpoint') for role in BINDINGS] or
                report['version'] != VERSION or report['protocol'] != PROTOCOL or
                routing['provider_version'] != POLICY or routing['classifier'] != 'swarm/task-v2' or
                routing['effort'] != 'auto' or set(routing) != {'provider_version', 'classifier', 'effort', *BINDINGS} or
                any(routing[role] != dict(binding, provider='unknown', expected_model='unknown', reasoning_levels=[], status='unknown')
                    for role, binding in BINDINGS.items())):
            raise SystemExit(MISMATCH)
    except (KeyError, TypeError, ValueError) as exc:
        raise SystemExit(MISMATCH) from exc
    return dict(version=report['version'], protocol=report['protocol'], policy=routing['provider_version'],
                **BINDINGS,
                swarmctl_sha256=hashlib.sha256(binary.read_bytes()).hexdigest())


def install(root, ctl):
    root = root.expanduser()
    if root.exists() or root.is_symlink():
        raise SystemExit('Refusing to replace existing installation')
    root = root.parent.resolve()/root.name
    ctl = ctl.expanduser().resolve(strict=True)
    if not ctl.is_file() or not os.access(ctl, os.X_OK):
        raise SystemExit('Expected an executable swarmctl')
    root.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.'+root.name+'.install-', dir=root.parent) as temporary:
        staged = Path(temporary)
        prepare(staged, ctl, root)
        root.mkdir(mode=0o700)
        try:
            for item in sorted(staged.iterdir(), key=lambda path: path.name == 'swarm-demo-mcp'):
                item.rename(root/item.name)
        except OSError:
            shutil.rmtree(root)
            raise
    return root/'swarm-demo-mcp'


def prepare(root, ctl, destination):
    source = Path(__file__).resolve().parents[2]/'examples/swarm-demo/app'
    env = dict(PATH='/usr/bin:/bin:/usr/sbin:/sbin', HOME=str(root), SWARM_HOME=str(root/'state'),
               GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')
    binary = root/'swarmctl'
    shutil.copyfile(ctl, binary)
    binary.chmod(0o700)
    version = subprocess.check_output([binary, 'version'], cwd=root, env=env, text=True, timeout=10).strip()
    if version != VERSION:
        raise SystemExit(f'Orca Demo requires Swarm Runtime {VERSION}')
    repo = root/'demo'
    repo.mkdir()
    for name in ('verify.py','intervals.py'):
        shutil.copyfile(source/name, repo/name)

    def run(*args):
        subprocess.check_output(args, cwd=repo, env=env, text=True, timeout=20)

    run('git','init','-q')
    run('git','add','--','verify.py','intervals.py')
    run('git','-c','user.name=Swarm Demo','-c','user.email=demo@example.invalid',
        '-c','core.hooksPath=/dev/null','commit','-qm','Synthetic interval demo')
    run(binary,'init','--project',repo)
    cf=root/'state/config.json'
    cfg=json.loads(cf.read_text())
    manifest = check_contract(binary, repo, env, cfg)
    cfg['projects']['demo'] = str(destination/'demo')
    verify={'verify':[sys.executable,'-I','-B','-c',
                      'import sys, runpy; sys.path.insert(0,"."); runpy.run_path("verify.py")']}
    cfg.update(roots=[],demo_sessions=True,actions=verify,checks=verify,workspace='git',
               worktrees=str(destination/'trees'),require_checks=True,parallel=1,write_slots=1,
               timeout_seconds=15,max_run_seconds=100)
    cf.write_text(json.dumps(cfg,indent=2))
    write_bridge(root, manifest)


def write_bridge(root, manifest):
    (root/'runtime-manifest.json').write_text(json.dumps(manifest, indent=2) + '\n')
    launcher=root/'swarm-demo-mcp'
    shutil.copyfile(Path(__file__).with_name(launcher.name),launcher)
    launcher.chmod(0o700)
    return launcher


if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root',type=Path,default=Path('~/.local/share/swarm-demo'))
    parser.add_argument('--bin',type=Path,default=Path(__file__).resolve().parents[2]/'bin/swarmctl')
    args=parser.parse_args()
    print(install(args.root,args.bin.resolve(strict=True)))
