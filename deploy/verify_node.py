"""Native binary + controlled offline takeover check; never deploys a service."""

import argparse
import hashlib
import json
import os
import platform
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path


def verify(binary, local):
    if sys.platform != 'linux' and not local:
        raise SystemExit('Linux host required; use --local for the local drill')
    blob = binary.read_bytes()
    fingerprint = hashlib.sha256(blob).hexdigest()
    if not local:
        machine = int.from_bytes(blob[18:20], 'little')
        if blob[:4] != b'\x7fELF' or machine != {'x86_64': 62, 'aarch64': 183}.get(platform.machine()):
            raise SystemExit('Not a native Linux amd64/arm64 binary')
    with tempfile.TemporaryDirectory(prefix='swarm-node-verify-') as temp:
        root = Path(temp).resolve()
        state = root / 'state'
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            address = f'127.0.0.1:{sock.getsockname()[1]}'
        env = dict(HOME=str(root), SWARM_HOME=str(state), SWARM_ADDR=address, PATH=os.environ['PATH'],
                   GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')

        def run(*args, success=True):
            p = subprocess.run([binary, *args], env=env, cwd=root, text=True, capture_output=True, timeout=8)
            if bool(p.returncode == 0) != success:
                raise RuntimeError('Unexpected result for ' + str(args))
            return p.stdout.strip()

        @contextmanager
        def serve(*args):
            p = subprocess.Popen([binary, 'serve', *args], env=env, cwd=root)
            try:
                for _ in range(100):
                    if p.poll() is not None:
                        raise RuntimeError('Temporary coordinator quit')
                    try:
                        with socket.create_connection(('127.0.0.1', int(address.split(':')[1])), .1):
                            break
                    except OSError:
                        time.sleep(.1)
                else:
                    raise RuntimeError('Temporary coordinator did not start')
                yield json.loads(run('health'))
            finally:
                p.terminate()
                p.wait(timeout=12)

        run('init')
        owner = json.loads(run('coordinator', 'status'))
        assert owner['generation'] == 1 and owner['owner'] == 'local'
        transfer = ('coordinator', 'transfer', 'local', '1', 'standby')
        with serve() as initial:
            assert initial['instance'] == owner['instance'] and initial['protocol'] == 'swarm/3'
            run(*transfer, success=False)
        assert json.loads(run(*transfer))['generation'] == 2
        run(*transfer, success=False)
        run('serve', 'local', '1', success=False)
        with serve('standby', '2') as restored:
            assert restored['instance'] == initial['instance']
        assert json.loads(run('coordinator', 'transfer', 'standby', '2', 'local'))['generation'] == 3
        run('serve', success=False)
        with serve('local', '3') as final:
            assert final['instance'] == initial['instance']
        repo = Path(__file__).resolve().parents[1]
        subprocess.run([sys.executable, '-B', repo/'integrations/candidate_channel.py', binary],
                       env=env, cwd=root, check=True, timeout=100)
        print(json.dumps(dict(version=initial['version'], protocol=initial['protocol'], sha256=fingerprint,
                              host=platform.system(), arch=platform.machine(), handoff='1->2->3',
                              linux_native=not local, candidate='local Git, two Go peers')))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', type=Path)
    parser.add_argument('--local', action='store_true', help='Run on this host; not a Linux release gate')
    args = parser.parse_args()
    if not __debug__:
        parser.error('Python assertions required')
    verify(args.binary.resolve(strict=True), args.local)
