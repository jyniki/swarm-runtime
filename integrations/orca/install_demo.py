#!/usr/bin/env python3
"""Install a standalone disposable-data demo, never change any Orca setting."""
from pathlib import Path
import argparse
import json
import os
import shutil
import subprocess
import sys


def install(root, ctl):
    source = Path(__file__).resolve().parents[2]/'examples/swarm-demo/app'
    root = root.expanduser().resolve()
    if root.exists():
        raise SystemExit('Refusing to replace existing installation')
    os.umask(0o077)
    root.mkdir(mode=0o700, parents=True)
    repo = root/'demo'
    repo.mkdir()
    for name in ('verify.py','intervals.py'):
        shutil.copyfile(source/name, repo/name)
    binary = root/'swarmctl'
    shutil.copyfile(ctl,binary)
    binary.chmod(0o700)
    env = dict(PATH='/usr/bin:/bin:/usr/sbin:/sbin', HOME=str(root),
               SWARM_HOME=str(root/'state'), GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')

    def run(*args):
        subprocess.check_output(args, cwd=repo, env=env, text=True)

    run('git','init','-q')
    run('git','add','--','verify.py','intervals.py')
    run('git','-c','user.name=Swarm Demo','-c','user.email=demo@example.invalid',
        '-c','core.hooksPath=/dev/null','commit','-qm','Synthetic interval demo')
    run(binary,'init','--project',repo)
    cf=root/'state/config.json'
    cfg=json.loads(cf.read_text())
    verify={'verify':[sys.executable,'-I','-B','-c',
                      'import sys, runpy; sys.path.insert(0,"."); runpy.run_path("verify.py")']}
    cfg.update(roots=[],demo_sessions=True,actions=verify,checks=verify,workspace='git',
               worktrees=str(root/'trees'),require_checks=True,parallel=1,write_slots=1,
               timeout_seconds=15,max_run_seconds=100)
    cf.write_text(json.dumps(cfg,indent=2))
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
