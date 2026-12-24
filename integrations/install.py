import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile

from release_assets import ALIASES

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


def install(destination, build):
    if destination.is_symlink():
        raise ValueError(f'Choose a real directory: {destination}')
    destination.mkdir(parents=True, exist_ok=True)
    for name in ENTRIES:
        if os.path.lexists(destination/name):
            raise FileExistsError(f'Entry already exists: {destination/name}')
    with tempfile.TemporaryDirectory(prefix='.swarm-install-', dir=destination) as tmp:
        stage = Path(tmp)
        binary = stage/'swarmctl'
        subprocess.run([*build, '-o', binary, './cmd/swarmctl'], check=True)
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
    target = os.environ.get('BIN')
    remove = sys.argv[1:] == ['--uninstall']
    if not target or not sys.argv[1:]:
        raise SystemExit('Specify a nonempty BIN directory')
    try:
        if remove:
            uninstall(Path(target).absolute())
        else:
            install(Path(target).absolute(), sys.argv[1:])
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        action = 'Uninstall' if remove else 'Install'
        raise SystemExit(f'{action} failed: {error}') from None
