#!/usr/bin/env python3
"""SW-014: leave an isolated Linux Run without a client, then inspect it over a new SSH session.

Run with --host rt_dev. No service installation, network changes, shared SSH
connection, repository transfer, or model invocation. Requires Linux pidfd and
an already installed ~/.local/bin/swarmctl. The temporary watchdog self-expires.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import select
import shutil
import socket
import subprocess
import sys
import time


# The first action cannot finish until the submitting remote process has exited.
# Each marker is exclusive, independently detecting duplicate execution.
ACTION = """import os, select, sys, time
from pathlib import Path
root = Path(__file__).parent
stage = sys.argv[1]
def stamp(name):
    with (root / name).open('x') as f:
        print(time.monotonic_ns(), file=f)
if stage == 'first':
    client = os.pidfd_open(int(sys.argv[2]))
    stamp('first_started')
    assert select.select([client], [], [], 15)[0]
    stamp('submitter_exited')
    time.sleep(3)  # margin for SSH exit; measured, not assumed by the verifier
    Path('first.txt').write_text('one')
elif stage == 'second':
    stamp('second_started')
    assert Path('first.txt').read_text() == 'one'
    Path('second.txt').write_text('two')
else:
    assert stage == 'verify'
    assert [Path(name+'.txt').read_text() for name in ['first', 'second']] == ['one', 'two']
    stamp('verified')
"""


def until(predicate, seconds):
    deadline = time.monotonic() + seconds
    while not predicate():
        if time.monotonic() >= deadline:
            raise TimeoutError("demo readiness or cleanup timeout")
        time.sleep(0.05)


def supervise(root, binary, env):
    """Detached watchdog owns only its own process, including on client failure."""
    os.setsid()
    with open(os.devnull, "r+b") as devnull:
        for fd in range(3):
            os.dup2(devnull.fileno(), fd)
    try:
        with subprocess.Popen([binary, "serve"], cwd=root, env=env) as service:
            try:
                deadline = time.monotonic() + 50
                while (
                    service.poll() is None
                    and not (root / "stop").exists()
                    and time.monotonic() < deadline
                ):
                    time.sleep(0.1)
            finally:
                service.terminate()
                try:
                    service.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    service.kill()
    finally:
        shutil.rmtree(root)


def remote(tag, phase):
    assert re.fullmatch("[0-9a-f]{32}", tag) and sys.platform == "linux"
    os.umask(0o077)
    root = Path("/tmp") / ("swarm-continuity-" + tag)
    binary = (Path.home() / ".local/bin/swarmctl").resolve(strict=True)
    src = root / "demo"
    env = dict(
        HOME=str(root),
        SWARM_HOME=str(root / "state"),
        PATH="/usr/bin:/bin",
        GIT_CONFIG_GLOBAL="/dev/null",
        GIT_CONFIG_NOSYSTEM="1",
    )

    def run(*args, body=""):
        return subprocess.check_output(args, cwd=src, env=env, text=True, input=body, timeout=6).strip()

    def cli(*args, body=""):
        return json.loads(run(binary, *args, body=body))

    def submit():
        plan = dict(
            project="demo",
            commander="manual",
            goal="SSH continuity",
            checks=["verify"],
            tasks=[
                dict(id="first", goal="write one", action="first", write=["first.txt"]),
                dict(
                    id="second",
                    goal="write two",
                    action="second",
                    depends=["first"],
                    write=["second.txt"],
                ),
            ],
        )
        return cli("submit", "-", "--key", "continuity", body=json.dumps(plan))["id"]

    if phase == "start":
        root.mkdir(mode=0o700)
        watchdog = None
        try:
            src.mkdir()
            run("git", "init", "-q")
            (src / "seed").write_text("demo")
            run("git", "add", "seed")
            run(
                "git",
                "-c",
                "user.name=Demo",
                "-c",
                "user.email=demo@example.invalid",
                "commit",
                "-qm",
                "base",
            )
            run(binary, "init", "--project", src)
            cfg = root / "state/config.json"
            config = json.loads(cfg.read_text())
            (root / "action.py").write_text(ACTION)
            command = [sys.executable, "-I", "-B", str(root / "action.py")]
            config.update(
                roots=[],
                workspace="git",
                worktrees=str(root / "trees"),
                require_checks=True,
                actions={"first": command + ["first", str(os.getpid())], "second": command + ["second"]},
                checks={"verify": command + ["verify"]},
                timeout_seconds=25,
            )
            cfg.write_text(json.dumps(config))
            with socket.socket() as reserve:
                reserve.bind(("127.0.0.1", 0))
                address = reserve.getsockname()
            env["SWARM_ADDR"] = "127.0.0.1:" + str(address[1])
            watchdog = os.fork()
            if not watchdog:
                try:
                    supervise(root, binary, env)
                finally:
                    os._exit(0)

            def listening():
                with socket.socket() as s:
                    s.settimeout(0.2)
                    return s.connect_ex(address) == 0

            until(listening, 6)
            health = cli("health")
            assert health["protocol"] == "swarm/2" and health["instance"] == config["instance"]
            rid = submit()
            until((root / "first_started").is_file, 8)
            attempts = cli("inspect", rid)["attempts"]
            assert (
                len(attempts) == 1
                and attempts[0]["task"] == "first"
                and attempts[0]["status"] == "running"
            )
            session = dict(
                id=rid, instance=health["instance"], address=env["SWARM_ADDR"], watchdog=watchdog
            )
            (root / "session.json").write_text(json.dumps(session))
            return dict(run_id=rid, first_attempt=attempts[0]["id"], ready=time.monotonic_ns())
        except BaseException:
            if watchdog is None:
                shutil.rmtree(root)
            elif root.exists():
                (root / "stop").touch()
            raise

    assert phase == "resume" and not root.is_symlink() and root.stat().st_uid == os.getuid()
    reconnected = time.monotonic_ns()
    session = json.loads((root / "session.json").read_text())
    env["SWARM_ADDR"] = session["address"]
    watchdog_fd = os.pidfd_open(session["watchdog"])
    try:
        timeline = {
            key: int((root / key).read_text())
            for key in ["first_started", "submitter_exited", "second_started", "verified"]
        }
        timeline["reconnected"] = reconnected
        assert timeline["verified"] < reconnected
        health = cli("health")
        assert health["instance"] == session["instance"]
        rid = session["id"]
        result = cli("inspect", rid)
        assert result["state"] == "awaiting_review" and result["id"] == rid
        attempts = result["attempts"]
        assert [(a["kind"], a["task"]) for a in attempts] == [
            ("worker", "first"),
            ("worker", "second"),
            ("integration", "@integration"),
        ]
        assert all(a["status"] == "done" for a in attempts)
        delivery = Path(result["delivery"]).resolve(strict=True)
        assert delivery.is_relative_to(root / "trees")
        assert [(delivery / name).read_text() for name in ("first.txt", "second.txt")] == ["one", "two"]
        evidence = cli("evidence", rid)
        assert evidence["configured_checks_passed"] and evidence["calls"] == []
        assert submit() == rid and cli("inspect", rid)["attempts"] == attempts
        assert not run("git", "status", "--porcelain")
        return dict(
            run_id=rid,
            version=health["version"],
            protocol=health["protocol"],
            timeline_ns=timeline,
            attempts=[a["id"] for a in attempts],
            delivery_sha256=hashlib.sha256(
                subprocess.check_output(["git", "diff", "--cached", "--binary"], env=env, cwd=delivery)
            ).hexdigest(),
            same_instance=True,
            original_clean=True,
            duplicate_suppressed=True,
            model_requests=0,
            configured_checks_passed=True,
            cleanup=True,
        )
    finally:
        (root / "stop").touch()
        if not select.select([watchdog_fd], [], [], 12)[0] or root.exists():
            raise RuntimeError("watchdog cleanup not confirmed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", required=True, help="Existing, verified SSH alias")
    args = parser.parse_args()
    if not __debug__ or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", args.host):
        parser.error("Require Python assertions and one SSH alias")
    tag = secrets.token_hex(16)
    source = Path(__file__).read_text()

    def visit(phase):
        script = f"DRILL = {tag!r}, {phase!r}\n" + source
        return json.loads(
            subprocess.check_output(
                [
                    "ssh",
                    "-T",
                    "-S",
                    "none",
                    "-o",
                    "ControlMaster=no",
                    "-o",
                    "BatchMode=yes",
                    "-o",
                    "ClearAllForwardings=yes",
                    "-o",
                    "StrictHostKeyChecking=yes",
                    "-o",
                    "ConnectTimeout=7",
                    args.host,
                    "python3 -I -B -",
                ],
                text=True,
                input=script,
                timeout=35,
            )
        )

    start = time.monotonic_ns()
    first = visit("start")
    closed = time.monotonic_ns()
    time.sleep(8)  # No client or polling connection during this interval.
    offline = time.monotonic_ns() - closed
    report = visit("resume")
    assert report["run_id"] == first["run_id"] and report["attempts"][0] == first["first_attempt"]
    t = report["timeline_ns"]
    t["ready"] = first["ready"]
    assert t["first_started"] < t["ready"] < t["submitter_exited"] < t["second_started"] < t["verified"]
    # Bound ready -> local disconnect by the *whole* first SSH invocation.
    # Compare durations only, not absolute clock values on two different hosts.
    assert closed - start < t["second_started"] - t["ready"] < t["verified"] - t["ready"] < offline
    report.update(
        first_session_ns=closed - start,
        client_absent_ns=offline,
        host=args.host,
        scenario="temporary Linux coordinator, two independent SSH sessions, fixed actions",
    )
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    if "DRILL" in globals():
        print(json.dumps(remote(*globals()["DRILL"])))
    else:
        main()
