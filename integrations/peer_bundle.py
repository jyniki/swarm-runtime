#!/usr/bin/env python3
"""Opt-in SW-019: an isolated Linux Git publisher for the synthetic API repository."""

import argparse
import json
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile

from dual_node import NODE_WRAPPER, peer_runner
from fixture import binary
from studio_service import ssh, ssh_options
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


REMOTE = r'/tmp/swarm-bundle-[0-9a-f]{32}'

INVENTORY = r'''
import json, os, stat

def require(path, kind):
    info = path.lstat()
    if not kind(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o022:
        raise SystemExit(3)

require(root, stat.S_ISDIR)
marker = root/'marker'
require(marker, stat.S_ISREG)
if marker.stat().st_size != 64 or marker.stat().st_nlink != 1:
    raise SystemExit(3)
require(root/'state', stat.S_ISDIR)
jobs = root/'state/node-jobs'
entries = []
if os.path.lexists(jobs):
    require(jobs, stat.S_ISDIR)
    entries = list(jobs.iterdir())
receipts = []
for job in entries:
    require(job, stat.S_ISDIR)
    if os.path.lexists(job/'receipt.json'):
        require(job/'receipt.json', stat.S_ISREG)
        receipts.append(job.name)
'''

VERIFY = r'''
import json, subprocess
if subprocess.check_output(['git','-C',root/'api','status','--porcelain']):
    raise SystemExit(4)
refs = subprocess.check_output(['git','-C',root/'hub.git','for-each-ref','--format=%(refname) %(objectname)'],text=True)
print(json.dumps(dict(line.split() for line in refs.splitlines())))
'''

CLEANUP = r'''
import shutil
if marker.read_text() != expected or len(entries) != len(receipts) or len(receipts) != len(verified):
    raise SystemExit(5)
for job in receipts:
    row = json.loads((jobs/job/'receipt.json').read_text())
    ref = 'refs/swarm/candidates/' + job
    result = row['Result']
    if (row['ID'] != job or row['Error'] or result['passed'] is not True
            or result['git_ref'] != ref or result['commit'] != verified[ref]):
        raise SystemExit(5)
shutil.rmtree(root)
if not os.path.lexists(root):
    print('removed')
'''


def visit(host, remote, script):
    if not re.fullmatch(REMOTE, remote):
        raise ValueError('expected an isolated bundle directory')
    src = f'from pathlib import Path\nroot=Path({remote!r})\n' + script
    return subprocess.check_output(ssh(host), input=src, text=True, timeout=25, stderr=subprocess.PIPE).strip()


def failure(exc):
    result = dict(error=type(exc).__name__)
    if isinstance(exc, subprocess.TimeoutExpired):
        result['timeout'] = exc.timeout
    if isinstance(exc, subprocess.CalledProcessError):
        result['exit'] = exc.returncode
    return result


def run(args):
    exe = binary(args.bin)
    runner = peer_runner(args.release, args.peer_sha256)
    wrapper = '#!/usr/bin/python3 -I\n' + runner + NODE_WRAPPER
    remote = '/tmp/swarm-bundle-' + secrets.token_hex(16)
    marker = secrets.token_hex(32)
    status = dict(host=args.host, remote=remote, stage='setup', cleanup='retained')
    print(json.dumps(status), file=sys.stderr, flush=True)

    def remove(verified):
        script = INVENTORY + f'expected={marker!r}\nverified={verified!r}\n' + CLEANUP
        if visit(args.host, remote, script) != 'removed':
            raise RuntimeError('cleanup unconfirmed')
        status['cleanup'] = 'removed'

    try:
        setup = 'import os\nos.umask(0o077)\nroot.mkdir(mode=0o700)\n' + runner + f'WRAPPER={wrapper!r}\n' + SETUP
        base = visit(args.host, remote, setup + f"\n(root/'marker').write_text({marker!r})\n")
        if not re.fullmatch(r'[0-9a-f]{40}|[0-9a-f]{64}', base):
            raise ValueError('invalid baseline')
        local = Path(tempfile.mkdtemp(prefix='bundle-')).resolve()
        status.update(stage='exercise', local=str(local))
        print(json.dumps(status), file=sys.stderr, flush=True)
        report = exercise(local, str(exe), (args.host, remote, base))
        status.update(stage='verify')
        refs = json.loads(visit(args.host, remote, INVENTORY + VERIFY))
        assert len(refs) == 2 and refs[report['api']['ref']] == report['api']['commit']
        status.update(stage='cleanup')
        remove(refs)
        shutil.rmtree(local)
    except (Exception, KeyboardInterrupt) as exc:
        status.update(failure(exc))
        if status['stage'] == 'setup':
            try:
                remove({})
            except (Exception, KeyboardInterrupt) as cleanup:
                status.update(cleanup='unknown', cleanup_error=failure(cleanup))
        elif status['stage'] == 'cleanup' and status['cleanup'] != 'removed':
            status.update(cleanup='unknown')
        status.update(reconcile=status['cleanup'] != 'removed' or 'local' in status)
        print(json.dumps(status), file=sys.stderr)
        raise SystemExit(130 if isinstance(exc, KeyboardInterrupt) else 1) from None
    report.update(peer_base=base, peer_release=args.release, peer_sha256=args.peer_sha256,
                  peer_receipts=len(refs), remote_clean=True, cleanup=True)
    print(json.dumps(report, indent=2))


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--host', required=True)
    p.add_argument('--inspect', metavar='REMOTE', help='Only count jobs and receipts for a retained peer fixture')
    p.add_argument('--bin', type=Path)
    p.add_argument('--release')
    p.add_argument('--peer-sha256')
    args = p.parse_args()
    if not __debug__:
        p.error('assertions required')
    ssh_options(args.host)
    options = args.bin, args.release, args.peer_sha256
    if args.inspect is not None:
        if any(value is not None for value in options) or not re.fullmatch(REMOTE, args.inspect):
            p.error('use only --host and --inspect /tmp/swarm-bundle-<32 hex digits>')
        try:
            counts = visit(args.host, args.inspect, INVENTORY + 'print(json.dumps(dict(jobs=len(entries), receipts=len(receipts))))')
            data = json.loads(counts)
            if not all(type(data[key]) is int for key in ('jobs', 'receipts')):
                raise ValueError('invalid inventory')
            print(json.dumps(dict(jobs=data['jobs'], receipts=data['receipts'])))
        except Exception as exc:
            print(json.dumps(dict(host=args.host, remote=args.inspect, stage='inspect', reconcile=True,
                                  **failure(exc))), file=sys.stderr)
            raise SystemExit(1) from None
    elif all(options):
        run(args)
    else:
        p.error('expected --bin, --release and --peer-sha256')


if __name__ == '__main__':
    main()
