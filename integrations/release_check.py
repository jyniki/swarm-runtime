#!/usr/bin/env python3
"""Rebuild and verify a local Swarm candidate without installing it or touching bin/."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ('darwin-arm64', 'linux-amd64')


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def snapshot(src):
    """Freeze the test inputs. Never attribute uncommitted changes to HEAD."""
    def git(*args):
        return subprocess.check_output(['git', *args], cwd=ROOT, text=True).strip()

    head = git('rev-parse', 'HEAD')
    dirty = bool(git('status', '--porcelain'))
    inputs = {}
    for pattern in ('*.go', 'go.mod', 'go.sum', 'Makefile', 'integrations/*.py',
                    'integrations/orca/*.py', 'integrations/orca/swarm-demo-mcp',
                    'examples/swarm-demo/app/*.py'):
        for path in ROOT.glob(pattern):
            if path.is_symlink() or not path.is_file():
                raise SystemExit(f'Unexpected source input: {path.name}')
            relative = path.relative_to(ROOT)
            target = src / relative
            target.parent.mkdir(exist_ok=True, parents=True)
            shutil.copyfile(path, target)
            inputs[str(relative)] = digest(target)
    dirty = dirty or bool(git('status', '--porcelain')) or head != git('rev-parse', 'HEAD')
    return dict(head=head, preflight_only=dirty,
                inputs_sha256=hashlib.sha256(json.dumps(inputs, sort_keys=True).encode()).hexdigest())


def verify(root, previous, go):
    src = root/'src'
    info = snapshot(src)
    old = root/'previous'
    shutil.copyfile(previous, old)
    info['previous_sha256'] = digest(old)
    env = {k: os.environ[k] for k in ('PATH', 'HOME', 'GOCACHE', 'GOPATH', 'GOMODCACHE',
                                      'TMPDIR', 'GOMAXPROCS') if k in os.environ}
    env.update(GOTOOLCHAIN='local', GOENV='off', GOWORK='off', GOPROXY='off', GOTELEMETRY='off',
               GOFLAGS='-mod=readonly', GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')

    def output(*cmd):
        return subprocess.check_output(cmd, cwd=src, env=env, text=True).strip()

    host = '-'.join(output(go, 'env', 'GOHOSTOS', 'GOHOSTARCH').splitlines())
    if host not in TARGETS:
        raise SystemExit(f'Unsupported candidate host: {host}')
    print(f'Checking {host}: {info}', flush=True)
    info.update(host=host, toolchain=output(go, 'version'))
    subprocess.run(['make', 'acceptance', 'GO='+go], cwd=src, env=env, check=True)
    native = src/'bin/swarmctl'
    upgrade = [sys.executable, '-B', 'integrations/orca/upgrade_check.py']
    duplicate = root/'renamed-candidate'
    shutil.copyfile(native, duplicate)
    rejected = subprocess.run([*upgrade, duplicate, native], cwd=src, env=env, text=True,
                              capture_output=True, timeout=30)
    if rejected.returncode != 1 or not rejected.stderr.startswith('Upgrade requires distinct binaries:'):
        raise SystemExit('Identical binary was not rejected for the expected reason')
    print('PASS: renaming a copy of the candidate cannot supply the previous build', flush=True)
    subprocess.run([*upgrade, old, native], cwd=src, env=env, check=True)
    info['version'] = output(native, 'version')
    other, = (t for t in TARGETS if t != host)
    system, arch = other.split('-')
    cross = src/'bin'/('swarmctl-'+other)
    subprocess.run([go, 'build', '-trimpath', '-ldflags=-s -w', '-o', cross, '.'],
                   cwd=src, env=dict(env, GOOS=system, GOARCH=arch, CGO_ENABLED='0'), check=True)
    return info, {'swarmctl-'+host: native, cross.name: cross}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('previous', help='trusted native Demo binary predating session_history')
    parser.add_argument('destination', help='new directory for binaries and local evidence')
    parser.add_argument('--go', default='go')
    args = parser.parse_args()
    if not args.previous or not args.destination:
        parser.error('set PREVIOUS=/path/to/old/swarmctl RELEASE_DIR=/new/directory')
    previous = Path(args.previous).resolve(strict=True)
    dest = Path(args.destination).absolute()
    if not previous.is_file() or dest.exists() or dest.is_symlink():
        parser.error('expected an existing previous binary and an unused output path')
    if not __debug__:
        parser.error('Python assertions must be enabled')
    with tempfile.TemporaryDirectory(prefix='swarm-release-') as tmp:
        info, artifacts = verify(Path(tmp).resolve(), previous, args.go)
        dest.mkdir(parents=True)
        for name, path in artifacts.items():
            shutil.copy(path, dest/name)
        info['sha256'] = {name: digest(dest/name) for name in artifacts}
        info['passed'] = ['make acceptance', 'identical binary rejected', 'upgrade and offline rollback']
        info['cross_compiled_only'] = [t for t in TARGETS if t != info['host']]
        (dest/'SHA256SUMS').write_text(''.join(f'{sha}  {name}\n' for name, sha in info['sha256'].items()))
        (dest/'local-check.json').write_text(json.dumps(info, indent=2)+'\n')
        print(f'Local {"preflight" if info["preflight_only"] else "check"} passed: {dest}')


if __name__ == '__main__':
    main()
