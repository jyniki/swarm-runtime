#!/usr/bin/env python3
"""SW-014: leave an isolated Linux Run without a client, then inspect it over a new SSH session.

Run with --host rt_dev. No service installation, network changes, shared SSH
connection, repository transfer, or model invocation. Requires Linux pidfd and
an installed Runtime on PATH under ~/.local/bin or a pinned opt release. The temporary watchdog self-expires.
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


class UserService:
    """Only operate on random transient units in this drill's namespace."""

    def __init__(self, root, binary, env):
        self.root, self.binary, self.env = root, binary, env
        self.prefix = root.name

    def ctl(self, generation, *args, check=True):
        return subprocess.run(
            ["systemctl", "--user", *args, f"{self.prefix}-{generation}.service"],
            capture_output=True,
            text=True,
            check=check,
            timeout=6,
        ).stdout.strip()

    def start(self, owner, generation):
        # env -i keeps any inherited user-manager configuration out of the fixture.
        subprocess.run(
            [
                "systemd-run",
                "--user",
                "--quiet",
                "--collect",
                f"--unit={self.prefix}-{generation}",
                "--service-type=exec",
                "-p",
                "Restart=on-failure",
                "-p",
                "RestartSec=1",
                "-p",
                "RuntimeMaxSec=90",
                "-p",
                "StartLimitIntervalSec=300",
                "-p",
                "StartLimitBurst=2",
                "-p",
                "TimeoutStopSec=5",
                "-p",
                "UMask=0077",
                "-p",
                f"WorkingDirectory={self.root}",
                "/usr/bin/env",
                "-i",
                *(f"{k}={v}" for k, v in self.env.items()),
                self.binary,
                "serve",
                owner,
                str(generation),
            ],
            check=True,
            timeout=8,
        )

    def stop(self, generation):
        status = self.ctl(generation, "show", "-p", "LoadState", "--value", check=False)
        if status == "not-found":
            return
        if status != "loaded":
            raise RuntimeError("cannot verify transient service state")
        self.ctl(generation, "stop")
        until(
            lambda: (
                self.ctl(generation, "show", "-p", "LoadState", "--value", check=False) == "not-found"
            ),
            5,
        )

    def describe(self, generation):
        properties = self.ctl(generation, "show", "-p", "InvocationID,ActiveState,NRestarts,MainPID")
        return dict(line.split("=", 1) for line in properties.splitlines())

    def exercise(self, cli, submit, rid, initial):
        generations = []
        usage = []
        boots = []

        def ready():
            try:
                return cli("health")["instance"] == initial["instance"]
            except subprocess.CalledProcessError:
                return False

        def rejected(*args):
            proc = subprocess.run(
                [self.binary, *args], env=self.env, cwd=self.root, capture_output=True, timeout=4
            )
            assert proc.returncode != 0 and (
                b"already active" in proc.stderr or b"stale coordinator" in proc.stderr
            )

        def check(owner, generation, snapshot):
            until(ready, 5)
            status = cli("coordinator", "status")
            assert (status["owner"], status["generation"], status["instance"]) == (
                owner,
                generation,
                initial["instance"],
            )
            boot = cli("health")["coordinator"]
            assert (boot["owner"], boot["generation"]) == (owner, generation)
            assert re.fullmatch("[0-9a-f]{24}", boot["boot_id"]) and boot["boot_id"] not in boots
            boots.append(boot["boot_id"])
            assert submit() == rid
            restored = cli("inspect", rid)
            assert restored == snapshot
            generations.append(status["generation"])
            usage.append(restored["goal"]["attempts_used"])
            assert cli("events", rid) == events
            assert cli("events", rid, str(events[-2]["seq"])) == events[-1:]

        pending = cli("inspect", rid)
        assert pending["state"] == "waiting" and len(pending["attempts"]) == 2
        goal = pending["goal"]
        assert goal["attempts_used"] == 2 and goal["budget"]["max_attempts"] == 3
        (decision,) = goal["decisions"]
        assert decision["status"] == "pending" and decision["task"] == "@integration"
        events = cli("events", rid)
        check("local", 1, pending)
        before = self.describe(1)
        assert (
            before["ActiveState"] == "active" and before["NRestarts"] == "0" and before["InvocationID"]
        )
        rejected("coordinator", "transfer", "local", "1", "standby")
        # The only injected failure targets the main process of our transient unit.
        self.ctl(1, "kill", "--kill-who=main", "--signal=SIGKILL")

        def restarted():
            info = self.describe(1)
            return (
                info["ActiveState"] == "active"
                and info["NRestarts"] == "1"
                and info["MainPID"] not in ("0", before["MainPID"])
                and info["InvocationID"] not in ("", before["InvocationID"])
            )

        until(restarted, 8)
        check("local", 1, pending)
        self.stop(1)
        assert cli("coordinator", "transfer", "local", "1", "standby")["generation"] == 2
        rejected("serve", "local", "1")
        self.start("standby", 2)
        check("standby", 2, pending)
        first_cursor = events[-1]["seq"]

        def approve():
            return cli("decide", rid, decision["id"], "approve", "--key", "demo-approval")

        approve()
        done = cli("wait", rid, "8")
        assert done["state"] == "ready" and done["goal"]["verified"] and not done["goal"]["accepted"]
        assert done["goal"]["attempts_used"] == 3 and done["goal"]["budget"] == goal["budget"]
        assert done["attempts"][:2] == pending["attempts"] and len(done["attempts"]) == 3
        assert done["goal"]["decisions"][0]["status"] == "approved"
        assert (done["goal"]["id"], done["goal"]["revision"]) == (goal["id"], goal["revision"])
        complete = cli("inspect", rid)
        events = cli("events", rid)
        assert events[-1]["seq"] > first_cursor
        self.stop(2)
        assert cli("coordinator", "transfer", "standby", "2", "local")["generation"] == 3
        rejected("serve", "standby", "2")
        rejected("serve", "local", "1")
        self.start("local", 3)
        check("local", 3, complete)
        approve()
        assert cli("inspect", rid) == complete and cli("events", rid) == events
        return dict(
            manager="systemd --user",
            transient=True,
            automatic_restarts=1,
            generations=generations,
            distinct_boots=len(boots),
            active_transfer_rejected=True,
            stale_launch_rejected=True,
            decision_preserved=True,
            approval_replay_suppressed=True,
            event_cursors=[first_cursor, events[-1]["seq"]],
            attempts_used=usage,
            delivery_verified=True,
            accepted=False,
        )


def delivery_record(root, env, cli, snapshot):
    rid = snapshot["id"]
    tree = Path(snapshot["delivery"]).resolve(strict=True)
    assert tree.is_relative_to(root / "trees")
    evidence, events = cli("evidence", rid), cli("events", rid)
    assert evidence["configured_checks_passed"] and evidence["calls"] == []
    assert events[-1]["seq"] == snapshot["event_cursor"]
    patch = subprocess.check_output(["git", "diff", "--cached", "--binary"], env=env, cwd=tree, timeout=4)
    assert patch and not subprocess.check_output(
        ["git", "status", "--porcelain"], env=env, cwd=root / "demo", timeout=4
    )
    return dict(snapshot=snapshot, evidence=evidence, events=events, patch=hashlib.sha256(patch).hexdigest())


def observe_delivery(root, binary, env):
    def read(*args):
        return json.loads(subprocess.check_output([binary, *args], cwd=root / "demo", env=env, timeout=4))

    rid = json.loads((root / "session.json").read_text())["id"]
    snapshot = read("inspect", rid)
    if snapshot["state"] != "awaiting_review":
        return
    assert snapshot["id"] == rid
    record = delivery_record(root, env, read, snapshot)
    with (root / "observed.json").open("x") as stream:
        json.dump(dict(record, at=time.monotonic_ns()), stream)


def confirm_delivery(before, current, timeline):
    at = before["at"]
    assert timeline["verified"] < at < timeline["reconnected"]
    assert before == dict(current, at=at)
    snapshot = current["snapshot"]
    assert snapshot["state"] == "awaiting_review"
    return dict(at=at, run=snapshot["id"], state=snapshot["state"], cursor=snapshot["event_cursor"],
                attempts=[a["id"] for a in snapshot["attempts"]], patch=current["patch"])


def verify_window(report, offline):
    receipt = report["offline_receipt"]
    t = report["timeline_ns"]
    assert receipt and t["verified"] < receipt["at"] < t["reconnected"]
    assert receipt["at"] - t["ready"] < offline
    assert receipt["run"] == report["run_id"] and receipt["state"] == "awaiting_review"
    assert receipt["attempts"] == report["attempts"] and receipt["patch"] == report["delivery_sha256"]


def supervise(root, binary, env, managed):
    """Detached watchdog owns only its own process, including on client failure."""
    os.setsid()
    with open(os.devnull, "r+b") as devnull:
        for fd in range(3):
            os.dup2(devnull.fileno(), fd)
    units = UserService(root, binary, env) if managed else None
    try:
        if units:
            try:
                units.start("local", 1)
                until((root / "stop").is_file, 65)
            finally:
                for generation in (1, 2, 3):
                    units.stop(generation)
            return
        with subprocess.Popen([binary, "serve"], cwd=root, env=env) as service:
            try:
                deadline = time.monotonic() + 50
                while (
                    service.poll() is None
                    and not (root / "stop").exists()
                    and time.monotonic() < deadline
                ):
                    if (root / "verified").is_file() and not (root / "observed.json").exists():
                        observe_delivery(root, binary, env)
                    time.sleep(0.1)
            finally:
                service.terminate()
                try:
                    service.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    service.kill()
    finally:
        if not units or all(
            units.ctl(g, "show", "-p", "LoadState", "--value", check=False) == "not-found"
            for g in (1, 2, 3)
        ):
            if not root.is_symlink() and root.stat().st_uid == os.getuid():
                shutil.rmtree(root)


def remote(tag, phase, managed, expected, release):
    assert re.fullmatch("[0-9a-f]{32}", tag) and sys.platform == "linux"
    os.umask(0o077)
    root = Path("/tmp") / ("swarm-continuity-" + tag)
    if release:
        assert expected and re.fullmatch("[0-9a-f]{7,40}", release)
        binary = Path.home() / ".local/opt/swarm" / release / "swarmctl"
        assert binary.resolve(strict=True) == binary
    else:
        binary = (Path.home() / ".local/bin/swarmctl").resolve(strict=True)
    fingerprint = hashlib.sha256(binary.read_bytes()).hexdigest()
    if expected and fingerprint != expected:
        raise ValueError("unexpected installed Runtime digest")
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
        if managed:
            plan["policy"] = dict(autonomy="L2", budget=dict(max_attempts=3))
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
                    supervise(root, binary, env, managed)
                finally:
                    os._exit(0)

            def listening():
                with socket.socket() as s:
                    s.settimeout(0.2)
                    return s.connect_ex(address) == 0

            until(listening, 6)
            health = cli("health")
            assert health["protocol"] == "swarm/4" and health["instance"] == config["instance"]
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
        stamps = ["first_started", "submitter_exited", "second_started"]
        if not managed:
            stamps.append("verified")
        timeline = {key: int((root / key).read_text()) for key in stamps}
        assert max(timeline.values()) < reconnected
        timeline["reconnected"] = reconnected
        health = cli("health")
        assert health["instance"] == session["instance"]
        rid = session["id"]
        service_evidence = {}
        if managed:
            service_evidence = UserService(root, binary, env).exercise(cli, submit, rid, health)
            timeline["verified"] = int((root / "verified").read_text())
            assert timeline["verified"] > reconnected
        result = cli("inspect", rid)
        assert result["state"] == ("ready" if managed else "awaiting_review") and result["id"] == rid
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
        current = delivery_record(root, env, cli, result)
        receipt = None
        if not managed:
            before = json.loads((root / "observed.json").read_text())
            receipt = confirm_delivery(before, current, timeline)
        assert submit() == rid and cli("inspect", rid)["attempts"] == attempts
        assert not run("git", "status", "--porcelain")
        return dict(
            run_id=rid,
            installed_sha256=fingerprint,
            service=service_evidence,
            version=health["version"],
            protocol=health["protocol"],
            timeline_ns=timeline,
            attempts=[a["id"] for a in attempts],
            delivery_sha256=current["patch"],
            offline_receipt=receipt,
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
    parser.add_argument(
        "--managed",
        action="store_true",
        help="Exercise transient systemd user units, crash restart and two fenced handoffs",
    )
    parser.add_argument(
        "--peer-sha256", help="Pin the installed Linux executable (required with --managed)"
    )
    parser.add_argument(
        "--release", help="Use ~/.local/opt/swarm/<commit>/swarmctl instead of the default"
    )
    args = parser.parse_args()
    if args.release is not None and not re.fullmatch("[0-9a-f]{7,40}", args.release):
        parser.error("expected a 7-40 digit lowercase Git revision")
    if (args.managed or args.release or args.peer_sha256 is not None) and not re.fullmatch(
        "[0-9a-f]{64}", args.peer_sha256 or ""
    ):
        parser.error("expected --peer-sha256 with verified lowercase SHA-256")
    if not __debug__ or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", args.host):
        parser.error("Require Python assertions and one SSH alias")
    tag = secrets.token_hex(16)
    source = Path(__file__).read_text()

    def visit(phase):
        params = tag, phase, args.managed, args.peer_sha256, args.release
        script = f"DRILL = {params!r}\n" + source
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
    assert closed - start < t["second_started"] - t["ready"] < offline
    if not args.managed:
        verify_window(report, offline)
    else:
        assert report["offline_receipt"] is None and t["verified"] > t["reconnected"]
    report.update(
        first_session_ns=closed - start,
        client_absent_ns=offline,
        host=args.host,
        scenario="systemd: offline workers, crash at approval, fenced handoff and return"
        if args.managed
        else "temporary Linux coordinator, two independent SSH sessions, fixed actions",
    )
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    if "DRILL" in globals():
        print(json.dumps(remote(*globals()["DRILL"])))
    else:
        main()
