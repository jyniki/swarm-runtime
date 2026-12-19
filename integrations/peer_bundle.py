#!/usr/bin/env python3
"""Opt-in SW-019: an isolated Linux Git publisher for the synthetic API repository."""

import argparse
import json
from pathlib import Path
import secrets
import subprocess
import tempfile

from dual_node import NODE_WRAPPER, peer_runner
from fixture import binary
from studio_service import ssh
from test_bundle import exercise


SETUP = r"""
repo=root/'api'
repo.mkdir()
env=dict(HOME=str(root),PATH='/usr/bin:/bin',SWARM_HOME=str(root/'state'),GIT_CONFIG_NOSYSTEM='1',
         GIT_CONFIG_GLOBAL='/dev/null',GIT_AUTHOR_DATE='2020-01-01T00:00:00Z',GIT_COMMITTER_DATE='2020-01-01T00:00:00Z')
def git(*args):
    return subprocess.check_output(['git','-c','core.hooksPath=/dev/null',*args],env=env,cwd=repo,text=True).strip()
git('init','-q')
(repo/'schema.txt').write_text('v1\n')
(repo/'repo').write_text('api')
git('add','--','repo','schema.txt')
git('-c','user.name=demo','-c','user.email=demo@example.invalid','-c','commit.gpgsign=false','commit','-qm','baseline')
git('remote','add','origin','https://example.invalid/swarm/api.git')
git('init','-q','--bare',str(root/'hub.git'))
git('remote','add','hub',str(root/'hub.git'))
checked('init','--project',repo,env=env,cwd=root)
(root/'node').write_text(WRAPPER)
(root/'node').chmod(0o700)
p=root/'state/config.json'
c=json.loads(p.read_text())
c.update(roots=[],workspace='git',worktrees=str(root/'trees'),actions={'peerwrite':['sh','-c','echo v2 > schema.txt']},
         candidate_push_remote={'api':'hub'})
p.write_text(json.dumps(c))
print(git('rev-parse','HEAD'))
"""


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--bin", type=Path, required=True)
    p.add_argument("--host", required=True)
    p.add_argument("--release", required=True)
    p.add_argument("--peer-sha256", required=True)
    args = p.parse_args()
    if not __debug__:
        p.error("assertions required")
    exe = binary(args.bin)
    runner = peer_runner(args.release, args.peer_sha256)
    wrapper = "#!/usr/bin/python3 -I\n" + runner + NODE_WRAPPER
    remote = "/tmp/swarm-bundle-" + secrets.token_hex(16)

    def visit(script):
        src = f"from pathlib import Path\nroot=Path({remote!r})\n" + script
        return subprocess.check_output(ssh(args.host), input=src, text=True, timeout=25).strip()

    visit("root.mkdir(mode=0o700)\n(root/'marker').write_text(root.name)")
    try:
        base = visit(runner + f"WRAPPER={wrapper!r}\n" + SETUP)
        with tempfile.TemporaryDirectory(prefix="bundle-") as tmp:
            report = exercise(Path(tmp).resolve(), str(exe), (args.host, remote, base))
        report.update(peer_base=base, peer_release=args.release, peer_sha256=args.peer_sha256)
        counts = visit("""
import subprocess,json
assert not subprocess.check_output(['git','-C',root/'api','status','--porcelain'])
refs=subprocess.check_output(['git','-C',root/'hub.git','for-each-ref','--format=%(refname) %(objectname)'],text=True)
print(json.dumps(dict(refs=dict(line.split() for line in refs.splitlines()),receipts=len(list((root/'state/node-jobs').glob('*/receipt.json'))))))
""")
        stats = json.loads(counts)
        assert stats["receipts"] == len(stats["refs"]) == 2  # successful bundle + mismatch case
        assert stats["refs"][report["api"]["ref"]] == report["api"]["commit"]
        report.update(peer_receipts=stats["receipts"], remote_clean=True)
    finally:
        removed = visit("""
import shutil,re
assert root.parent==Path('/tmp') and re.fullmatch('swarm-bundle-[0-9a-f]{32}',root.name)
assert not root.is_symlink() and (root/'marker').read_text()==root.name
shutil.rmtree(root)
print(not root.exists())
""")
        if removed != "True":
            raise RuntimeError("remote fixture cleanup failed")
    print(json.dumps(dict(**report, cleanup=True), indent=2))


if __name__ == "__main__":
    main()
