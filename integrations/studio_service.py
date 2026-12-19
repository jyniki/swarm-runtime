"""Install or inspect one explicitly authorized synthetic Linux Studio service. Never transfers a binary."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import sys
import time

UNIT = "swarm-demo.service"
ADDRESS = "127.0.0.1:8741"
ROOT = Path.home() / ".local/share/swarm-studio-demo"


def run(*args, **kw):
    return subprocess.run(
        args, check=True, capture_output=True, text=True, timeout=20, **kw
    ).stdout.strip()


def system(*args):
    return run("systemctl", "--user", *args, UNIT)


def unit_text(exe, env):
    return f"""[Unit]
Description=Swarm Studio isolated Demo
ConditionPathExists={ROOT}/state/coordinator.json
StartLimitIntervalSec=60
StartLimitBurst=3
[Service]
Type=exec
WorkingDirectory={ROOT}/demo
ExecStart=/usr/bin/env -i {" ".join(k + "=" + v for k, v in env.items())} {exe} serve local 1
UMask=0077
KillMode=mixed
TimeoutStopSec=75
Restart=on-failure
RestartSec=3
[Install]
WantedBy=default.target
"""


def initialize(exe, env, programs, verify):
    repo = ROOT / "demo"
    state = ROOT / "state"
    ROOT.mkdir(parents=True, mode=0o700)
    repo.mkdir()

    def cmd(*args):
        return run(*args, env=env, cwd=repo)

    cmd("git", "init", "-q")
    (repo / "verify.py").write_text(verify)
    cmd("git", "add", "verify.py")
    cmd(
        "git",
        "-c",
        "user.name=demo",
        "-c",
        "user.email=demo@example.invalid",
        "commit",
        "-qm",
        "baseline",
    )
    cmd(exe, "init", "--project", repo)
    path = state / "config.json"
    cfg = json.loads(path.read_text())
    # Each operation writes only its own checkout. No shared barrier files survive between Runs.
    actions = {}
    for action, name in [("normalize", "intervals.py"), ("serialize", "serialize.py")]:
        code = f"from pathlib import Path; Path({name!r}).write_text({programs[name]!r})"
        actions[action] = ["/usr/bin/python3", "-I", "-B", "-c", code]
    cfg.update(
        studio_demo=True,
        roots=[],
        worktrees=str(ROOT / "trees"),
        workspace="git",
        actions=actions,
        checks={"verify": ["/usr/bin/python3", "-B", "verify.py"]},
        project_checks={"demo": ["verify"]},
        require_checks=True,
        parallel=2,
        write_slots=2,
        max_inference_requests=16,
        max_run_seconds=300,
    )
    path.write_text(json.dumps(cfg))
    cmd(exe, "studio", "grant", "demo", "--control")


def validate(action, release, digest):
    if (
        action not in ("enable", "status")
        or not re.fullmatch("[0-9a-f]{7,40}", release)
        or not re.fullmatch("[0-9a-f]{64}", digest)
    ):
        raise ValueError("require action, release commit and SHA-256")


def remote(action, release, digest, programs, verify):
    validate(action, release, digest)
    os.umask(0o077)
    home = Path.home()
    exe = home / ".local/opt/swarm" / release / "swarmctl"
    unit = home / ".config/systemd/user" / UNIT
    if sys.platform != "linux" or os.getuid() == 0 or not re.fullmatch("/[a-zA-Z0-9_./-]+", str(home)):
        raise RuntimeError("requires an unprivileged Linux user with a simple absolute home path")
    if (
        any(p.resolve() != p for p in (ROOT, exe, unit))
        or hashlib.sha256(exe.read_bytes()).hexdigest() != digest
    ):
        raise RuntimeError("unexpected path or executable")
    env = dict(
        HOME=str(ROOT),
        SWARM_HOME=str(ROOT / "state"),
        SWARM_ADDR=ADDRESS,
        PATH="/usr/bin:/bin",
        GIT_CONFIG_GLOBAL="/dev/null",
        GIT_CONFIG_NOSYSTEM="1",
        GIT_TERMINAL_PROMPT="0",
        NO_PROXY="127.0.0.1,localhost",
    )
    definition = unit_text(exe, env)
    if action == "enable":
        if (
            os.path.lexists(ROOT)
            or os.path.lexists(unit)
            or system("show", "-p", "LoadState", "--value") != "not-found"
        ):
            raise RuntimeError("existing demo state or unit: refusing to replace")
        with socket.socket() as s:
            s.bind(("127.0.0.1", 8741))
        initialize(exe, env, programs, verify)
        unit.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with unit.open("x") as f:
            f.write(definition)
        run("systemctl", "--user", "daemon-reload")
    if (
        unit.read_text() != definition
        or system("show", "-p", "FragmentPath", "--value") != str(unit)
        or system("show", "-p", "DropInPaths", "--value")
    ):
        raise RuntimeError("unexpected unit definition or override")
    try:
        if action == "enable":
            system("enable", "--now")
        pid = int(system("show", "-p", "MainPID", "--value"))
        if pid <= 0 or system("is-active") != "active" or system("is-enabled") != "enabled":
            raise RuntimeError("expected enabled running unit with pinned executable")
        for i in range(40):
            try:
                health = json.loads(run(exe, "health", env=env, cwd=ROOT / "demo"))
                break
            except subprocess.CalledProcessError:
                if i == 39:
                    raise
                time.sleep(0.1)
        if Path(f"/proc/{pid}/exe").resolve() != exe:
            raise RuntimeError("unexpected running executable")
        cfg = json.loads((ROOT / "state/config.json").read_text())
        boot = health["coordinator"]
        (grant,) = cfg["client_grants"]
        if not (
            cfg["projects"] == {"demo": str(ROOT / "demo")}
            and not cfg["nodes"]
            and not cfg["roots"]
            and grant["client"] == "studio"
            and grant["project"] == "demo"
            and grant["control"]
        ):
            raise RuntimeError("unexpected grant scope")
        if not (
            cfg["studio_demo"]
            and health["protocol"] == "swarm/2"
            and health["instance"] == cfg["instance"]
            and boot["owner"] == "local"
            and boot["generation"] == 1
            and re.fullmatch("[0-9a-f]{24}", boot["boot_id"])
        ):
            raise RuntimeError("unexpected instance or boot identity")
        return dict(
            unit=UNIT,
            enabled=True,
            active=True,
            release=release,
            sha256=digest,
            coordinator=boot,
            instance=health["instance"],
            address=ADDRESS,
            protocol=health["protocol"],
            demo=True,
            original_clean=not run("git", "status", "--porcelain", env=env, cwd=ROOT / "demo"),
        )
    except BaseException:
        if action == "enable":
            system("disable", "--now")
        raise


def ssh_options(host):
    if not re.fullmatch("[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", host):
        raise ValueError("require verified SSH alias")
    return [
        "ssh",
        "-T",
        "-S",
        "none",
        "-o",
        "ControlMaster=no",
        "-o",
        "BatchMode=yes",
        "-o",
        "StrictHostKeyChecking=yes",
        "-o",
        "ForwardAgent=no",
        "-o",
        "ConnectTimeout=7",
    ]


def ssh(host):
    return [*ssh_options(host), "-o", "ClearAllForwardings=yes", host, "python3 -I -B -"]


def main():
    from studio_demo import PROGRAMS, VERIFY

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["enable", "status"])
    parser.add_argument("--host", required=True)
    parser.add_argument("--release", required=True)
    parser.add_argument("--peer-sha256", required=True)
    args = parser.parse_args()
    validate(args.action, args.release, args.peer_sha256)
    params = args.action, args.release, args.peer_sha256, PROGRAMS, VERIFY
    source = f"SERVICE = {params!r}\n" + Path(__file__).read_text()
    subprocess.run(ssh(args.host), input=source, text=True, check=True, timeout=60)


if __name__ == "__main__":
    if "SERVICE" in globals():
        print(json.dumps(remote(*globals()["SERVICE"]), indent=2))
    else:
        main()
