import os
from pathlib import Path
import subprocess
import sys
import tempfile

from release_assets import ALIASES


def install(destination, build):
    names = ('swarmctl', *ALIASES)
    if destination.is_symlink():
        raise ValueError(f'Choose a real directory: {destination}')
    destination.mkdir(parents=True, exist_ok=True)
    for name in names:
        if os.path.lexists(destination/name):
            raise FileExistsError(f'Entry already exists: {destination/name}')
    with tempfile.TemporaryDirectory(prefix='.swarm-install-', dir=destination) as tmp:
        stage = Path(tmp)
        binary = stage/'swarmctl'
        subprocess.run([*build, '-o', binary, './cmd/swarmctl'], check=True)
        binary.chmod(0o755)
        for alias in ALIASES:
            (stage/alias).symlink_to('swarmctl')
        created = []
        try:
            for name in names:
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
    target = os.environ.get('SWARM_INSTALL_DIR')
    if not target or not sys.argv[1:]:
        raise SystemExit('Use make install with a nonempty BIN directory')
    try:
        install(Path(target).absolute(), sys.argv[1:])
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        raise SystemExit(f'Install failed: {error}') from None
