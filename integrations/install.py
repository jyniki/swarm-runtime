import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile

ALIASES = ('swarm', 'swarmd', 'swarm-mcp')

RECEIPT = '.swarm-install.json'
COMMANDS = ('swarmctl', *ALIASES)
ENTRIES = (*COMMANDS, RECEIPT)


def record(folder):
    receipt = (folder/RECEIPT).lstat()
    if not stat.S_ISREG(receipt.st_mode) or receipt.st_uid != os.getuid():
        raise ValueError('Expected a local installation receipt owned by the current user')
    files = {}
    for name in COMMANDS:
        path = folder/name
        info = path.lstat()
        if info.st_uid != os.getuid():
            raise ValueError(f'Unexpected owner: {name}')
        if name == 'swarmctl':
            if not stat.S_ISREG(info.st_mode):
                raise ValueError('Expected a regular swarmctl binary')
            with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as stream:
                if not os.path.samestat(info, os.fstat(stream.fileno())):
                    raise ValueError('Binary changed during verification')
                checksum = hashlib.sha256()
                for block in iter(lambda: stream.read(1024 * 1024), b''):
                    checksum.update(block)
        elif not stat.S_ISLNK(info.st_mode) or os.readlink(path) != 'swarmctl':
            raise ValueError(f'Expected a local swarmctl alias: {name}')
        files[name] = [info.st_dev, info.st_ino, info.st_mode, info.st_mtime_ns]
    return json.dumps(dict(files=files, sha256=checksum.hexdigest(), receipt=receipt.st_ino), sort_keys=True).encode() + b'\n'


def verify(folder):
    expected = record(folder)
    fd = os.open(folder/RECEIPT, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, 'rb') as stream:
        if stream.read(len(expected)+1) != expected:
            raise ValueError('Installation changed; check the original BIN directory and receipt')
    return expected


def uninstall(destination):
    if destination.is_symlink() or not destination.is_dir():
        raise ValueError(f'Choose a real installation directory: {destination}')
    expected = verify(destination)
    stage = Path(tempfile.mkdtemp(prefix='.swarm-remove-', dir=destination))
    moved = []
    try:
        for name in (*ALIASES, 'swarmctl', RECEIPT):
            (destination/name).rename(stage/name)
            moved.append(name)
        if verify(stage) != expected:
            raise ValueError('Installation replaced during removal')
    except BaseException:
        for name in reversed(moved):
            try:
                os.link(stage/name, destination/name, follow_symlinks=False)
            except OSError:
                continue
            (stage/name).unlink()
        if any(stage.iterdir()):
            raise RuntimeError(f'Concurrent change; inspect preserved files in {stage}') from None
        stage.rmdir()
        raise
    for name in moved:
        (stage/name).unlink()
    stage.rmdir()


def copy_package(binary):
    root = Path(__file__).resolve().parent
    source, manifest = root/'bin/swarmctl', root/'package.json'
    if source.parent.is_symlink() or any(p.is_symlink() or not p.is_file() for p in (source, manifest)):
        raise ValueError('Expected regular package.json and bin/swarmctl in the extracted platform package')
    info = json.loads(manifest.read_bytes())
    host = os.uname()
    platform = {('Darwin', 'arm64'): 'darwin-arm64', ('Linux', 'x86_64'): 'linux-amd64'}.get(
        (host.sysname, host.machine))
    if not platform or not isinstance(info, dict) or info.get('platform') != platform:
        raise ValueError('Wrong platform package for this host')
    with source.open('rb') as src, binary.open('xb') as dst:
        shutil.copyfileobj(src, dst)
    with binary.open('rb') as stream:
        digest = hashlib.file_digest(stream, 'sha256').hexdigest()
    if not binary.stat().st_size or digest != info.get('sha256'):
        raise ValueError('Packaged swarmctl checksum mismatch')


def install(destination, build=None):
    if destination.is_symlink():
        raise ValueError(f'Choose a real directory: {destination}')
    destination.mkdir(parents=True, exist_ok=True)
    for name in ENTRIES:
        if os.path.lexists(destination/name):
            raise FileExistsError(f'Entry already exists: {destination/name}')
    with tempfile.TemporaryDirectory(prefix='.swarm-install-', dir=destination) as tmp:
        stage = Path(tmp)
        binary = stage/'swarmctl'
        if build:
            subprocess.run([*build, '-o', binary, './cmd/swarmctl'], check=True)
        else:
            copy_package(binary)
        binary.chmod(0o755)
        for alias in ALIASES:
            (stage/alias).symlink_to('swarmctl')
        with (stage/RECEIPT).open('xb') as receipt:
            receipt.write(record(stage))
        created = []
        try:
            for name in ENTRIES:
                os.link(stage/name, destination/name, follow_symlinks=False)
                created.append(name)
        except BaseException:
            for name in reversed(created):
                try:
                    if os.path.samestat((stage/name).lstat(), (destination/name).lstat()):
                        (destination/name).unlink()
                except FileNotFoundError:
                    pass
            raise


if __name__ == '__main__':
    if sys.version_info < (3, 11):
        raise SystemExit('Swarm installer requires Python 3.11+. Run python3 --version to check your interpreter.')
    parser = argparse.ArgumentParser(description='Install or remove the four Swarm Runtime commands', allow_abbrev=False)
    parser.add_argument('action', choices=('install', 'uninstall', 'build'))
    parser.add_argument('--bin', required=True, action='append', metavar='DIRECTORY', help='Explicit installation directory')
    args, build = parser.parse_known_args()
    if len(args.bin) != 1 or not args.bin[0] or (args.action == 'build') != bool(build):
        parser.error('Specify --bin exactly once with a nonempty directory; extra arguments are only for source builds')
    target = Path(args.bin[0]).absolute()
    try:
        if args.action == 'uninstall':
            uninstall(target)
        else:
            install(target, build)
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        raise SystemExit(f'{args.action.capitalize()} failed: {error}') from None
