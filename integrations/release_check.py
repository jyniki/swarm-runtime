#!/usr/bin/env python3
"""Rebuild and verify a local Swarm candidate without installing it or touching bin/."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
import zipfile

from fixture import git_env
from release_assets import DEMO, package
from release_inventory import inventory
from release_notices import runtime_files

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ('darwin-arm64', 'linux-amd64')


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def snapshot(src, repo=ROOT):
    """Build clean candidates from a pinned tree, never an overlay of the checkout."""
    def git(*args):
        return subprocess.check_output(['git', '-c', 'core.fsmonitor=false', *args],
                                       cwd=repo, env=git_env())

    head = None
    # A source archive may itself be unpacked inside an unrelated Git repo.
    if (repo/'.git').exists():
        if Path(os.fsdecode(git('rev-parse', '--show-toplevel')).rstrip('\n')).resolve() != repo.resolve():
            raise SystemExit('Unexpected Git root for candidate')
        head = git('rev-parse', '--verify', 'HEAD^{commit}').decode().strip()
    clean = head is not None and not git('status', '--porcelain', '--untracked-files=all')
    if clean:
        # Ignored files never reach go build, including ignored *.go files.
        with zipfile.ZipFile(io.BytesIO(git('archive', '--format=zip', head))) as archive:
            for entry in archive.infolist():
                if entry.is_dir():
                    continue
                mode = entry.external_attr >> 16
                if stat.S_ISLNK(mode):
                    raise SystemExit(f'Unexpected source symlink: {entry.filename}')
                target = Path(archive.extract(entry, src))
                if mode & 0o111:
                    target.chmod(0o755)
    else:
        copy_preflight_inputs(repo, src)
    inputs = {str(path.relative_to(src)): digest(path) for path in src.rglob('*') if path.is_file()}
    return dict(head=head, preflight_only=not clean,
                inputs_sha256=hashlib.sha256(json.dumps(inputs, sort_keys=True).encode()).hexdigest())


def copy_preflight_inputs(repo, src):
    """A dirty checkout or unpacked source can run the same checks, not claim a release."""
    for pattern in ('cmd/swarmctl/**/*.go', 'go.mod', 'go.sum', 'Makefile', 'internal/**/*.go',
                    'pkg/**/*.go', 'deploy/swarm-node.py', 'integrations/*.py', 'docs/INSTALL.md',
                    'integrations/orca/*.py', 'integrations/orca/swarm-demo-mcp', 'integrations/multica/**/*.py',
                    *DEMO):
        for path in repo.glob(pattern):
            relative = path.relative_to(repo)
            if path.is_symlink() or not path.is_file() or path.resolve() != repo.resolve()/relative:
                raise SystemExit(f'Unexpected source input: {path.name}')
            target = src / relative
            target.parent.mkdir(exist_ok=True, parents=True)
            shutil.copyfile(path, target)


def build_env():
    env = {k: os.environ[k] for k in ('PATH', 'HOME', 'GOCACHE', 'GOPATH', 'GOMODCACHE',
                                      'TMPDIR', 'GOMAXPROCS') if k in os.environ}
    env.update(GOTOOLCHAIN='local', GOENV='off', GOWORK='off', GOPROXY='off', GOTELEMETRY='off',
               GOFLAGS='-mod=readonly', GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')
    return env


def verify(root, go):
    src = root/'src'
    info = snapshot(src)
    env = build_env()

    def output(*cmd):
        return subprocess.check_output(cmd, cwd=src, env=env, text=True).strip()

    host = '-'.join(output(go, 'env', 'GOHOSTOS', 'GOHOSTARCH').splitlines())
    if host not in TARGETS:
        raise SystemExit(f'Unsupported candidate host: {host}')
    print(f'Checking {host}: {info}', flush=True)
    info.update(host=host, toolchain=output(go, 'version'))
    subprocess.run(['make', 'acceptance', 'GO='+go], cwd=src, env=env, check=True)
    native = src/'bin/swarmctl'
    info['version'] = output(native, 'version')
    other, = (t for t in TARGETS if t != host)
    cross = src/'bin'/('swarmctl-'+other)
    subprocess.run(['make', other.split('-')[0], 'GO='+go], cwd=src, env=env, check=True)
    binaries = {'swarmctl-'+host: native, cross.name: cross}
    packages = {}
    for name, path in binaries.items():
        build = json.loads(output(go, 'version', '-m', '-json', path))
        platform = name.removeprefix('swarmctl-')
        report = inventory(build, platform, info['version'], digest(path))
        packages[platform] = runtime_files(src, path, build, platform, go, env)
        (root/(name+'.cdx.json')).write_text(json.dumps(report, indent=2)+'\n')
    binaries.update(package(root, info, packages))
    return info, binaries


def main():
    if sys.version_info < (3, 11):
        raise SystemExit('Release checks require Python 3.11+. Put a supported python3 first on PATH.')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('destination', help='new directory for binaries and local evidence')
    parser.add_argument('--go', default='go')
    args = parser.parse_args()
    if not args.destination:
        parser.error('set RELEASE_DIR=/new/directory')
    dest = Path(args.destination).absolute()
    if dest.exists() or dest.is_symlink():
        parser.error('expected an unused output path')
    if not __debug__:
        parser.error('Python assertions must be enabled')
    with tempfile.TemporaryDirectory(prefix='swarm-release-') as tmp:
        root = Path(tmp).resolve()
        info, artifacts = verify(root, args.go)
        artifacts.update({x.name: x for x in root.glob("swarmctl-*.cdx.json")})
        dest.mkdir(parents=True)
        for name, path in artifacts.items():
            shutil.copy(path, dest/name)
        info['sha256'] = {name: digest(dest/name) for name in artifacts}
        info['passed'] = ['make acceptance', 'fresh instance, current format and same-version restart',
                          'package contents', 'native package install, uninstall and reinstall',
                          'packaged native diagnostic detects missing endpoints', 'unpacked native CLI and Demo smoke']
        info['cross_compiled_only'] = [t for t in TARGETS if t != info['host']]
        (dest/'local-check.json').write_text(json.dumps(info, indent=2)+'\n')
        checksums = {**info['sha256'], 'local-check.json': digest(dest/'local-check.json')}
        (dest/'SHA256SUMS').write_text(''.join(f'{sha}  {name}\n' for name, sha in checksums.items()))
        print(f'Local {"preflight" if info["preflight_only"] else "check"} passed: {dest}')


if __name__ == '__main__':
    main()
