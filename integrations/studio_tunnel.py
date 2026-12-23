"""Temporary loopback-only Studio connection to an already provisioned synthetic Demo."""

import argparse
from contextlib import contextmanager
import json
import os
from pathlib import Path
import re
import signal
import socket
import subprocess
import tempfile
import select

from studio_service import ADDRESS, ssh, ssh_options

# Only emit the scoped descriptor after checking the expected instance and the one allowed grant.
READ = """import hashlib, json, os, stat, sys
from pathlib import Path
state=Path.home()/'.local/share/swarm-studio-demo/state'
path=state/'studio.json'
info=path.lstat()
if path.resolve()!=path or not stat.S_ISREG(info.st_mode) or info.st_uid!=os.getuid() or info.st_mode & 0o077 or info.st_size>16384:
    sys.exit('invalid Demo descriptor')
cfg=json.loads((state/'config.json').read_text())
grant,=cfg['client_grants']
d=json.loads(path.read_text())
if not (cfg['instance']==d['instance']==expected and cfg['studio_demo'] and grant['project']=='demo' and grant['client']==d['client']=='studio' and grant['control'] and grant['digest']==hashlib.sha256(d['token'].encode()).hexdigest()):
    sys.exit('wrong Demo scope')
print(json.dumps({k:d[k] for k in ('instance','address','client','protocol','token')}))
"""


@contextmanager
def tunnel(host, instance, root):
    if not re.fullmatch("[0-9a-f]{24}", instance):
        raise ValueError("expected Demo instance ID")
    query = ssh(host)
    # Do not inherit extra forwards from the host alias. Only this process owns the tunnel.
    options = ssh_options(host)
    config = subprocess.check_output([*options, "-G", host], text=True, timeout=8)
    if any(
        line.startswith(("localforward ", "remoteforward ", "dynamicforward ", "localcommand "))
        for line in config.splitlines()
    ):
        raise RuntimeError("use a dedicated alias without additional forwards or local commands")
    data = subprocess.check_output(query, input=f"expected={instance!r}\n" + READ, text=True, timeout=15)
    profile = json.loads(data)
    if (profile["address"], profile["protocol"], profile["client"], profile["instance"]) != (
        ADDRESS,
        "swarm/4",
        "studio",
        instance,
    ):
        raise RuntimeError("wrong Demo endpoint")
    state = root / "state"
    state.mkdir(mode=0o700, exist_ok=True)
    path = state / "studio.json"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    endpoint = f"127.0.0.1:{port}"
    profile["address"] = endpoint
    cmd = [
        *options,
        "-N",
        "-o",
        "ExitOnForwardFailure=yes",
        "-o",
        "GatewayPorts=no",
        "-o",
        "PermitLocalCommand=yes",
        "-o",
        "LocalCommand=echo swarm-forward-ready",
        "-L",
        endpoint + ":" + ADDRESS,
        host,
    ]
    proc = subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE)
    try:
        if (
            not select.select([proc.stdout], [], [], 12)[0]
            or proc.stdout.readline() != b"swarm-forward-ready\n"
            or proc.poll() is not None
        ):
            raise RuntimeError("SSH did not confirm the forward")
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            with os.fdopen(fd, "w") as f:
                json.dump(profile, f)
            yield state, endpoint, proc
        finally:
            path.unlink(missing_ok=True)
    finally:
        if proc.poll() is None:
            proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        proc.stdout.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", required=True)
    parser.add_argument("--instance", required=True)
    args = parser.parse_args()

    def stop(*_):
        raise SystemExit(0)

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    with tempfile.TemporaryDirectory(prefix="swarm-studio-") as tmp:
        with tunnel(args.host, args.instance, Path(tmp)) as (state, _, proc):
            print(state / "studio.json", flush=True)
            raise SystemExit(proc.wait())


if __name__ == "__main__":
    main()
