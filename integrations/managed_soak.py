#!/usr/bin/env python3
"""Bounded 24-hour synthetic Runtime soak. Start or inspect one isolated Linux user unit."""

import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess
import sys
import tempfile
import time

DAY = 24 * 3600
PERIOD = 60
MAX_GAP = 100


def fingerprint(exe):
    if exe.resolve(strict=True) != exe:
        raise ValueError("unexpected executable symlink")
    return hashlib.sha256(exe.read_bytes()).hexdigest()


def observe(check, save, duration, period=PERIOD, max_gap=MAX_GAP):
    boot = last = time.monotonic()
    wall = time.time()
    peak = count = 0
    while True:
        check()
        now = time.monotonic()
        peak = max(peak, now - last)
        if peak > max_gap or abs(time.time() - wall - (now - boot)) > 5:
            raise RuntimeError("monitoring interrupted")
        if count == 0:
            first_sample = now
        elapsed = now - first_sample
        last = now
        count += 1
        save(samples=count, elapsed_seconds=elapsed, peak_gap_seconds=peak)
        if elapsed >= duration:
            return
        time.sleep(min(period, duration - elapsed))


def exercise(exe, expected, demo_instance, save, duration=DAY, period=PERIOD):
    # Same fixed two-writer fixture as the CLI contract test, no model or user workspace.
    assert fingerprint(exe) == expected
    with demo_instance(exe) as (state, repo, run, env):
        config = json.loads((state / "config.json").read_text())
        request = state / "request.json"
        request.write_text(json.dumps(dict(
            project="demo", commander="manual", goal="synthetic soak", source="cli",
            policy=dict(autonomy="L2", budget=dict(max_attempts=3)), checks=["verify"],
            tasks=[dict(id=n, goal=n, action=n, write=[f]) for n, f in
                   [("normalize", "intervals.py"), ("serialize", "serialize.py")]],
        )))

        def cli(*args):
            return json.loads(run(exe, *args).stdout)

        def submit():
            return cli("submit", request, "--key", "soak")["id"]

        @contextmanager
        def runtime():
            assert fingerprint(exe) == expected
            proc = subprocess.Popen([exe, "serve"], cwd=repo, env=env, stderr=subprocess.DEVNULL)
            try:
                for _ in range(120):
                    if proc.poll() is not None:
                        raise RuntimeError("coordinator exited")
                    if run(exe, "health", check=False).returncode == 0:
                        break
                    time.sleep(.05)
                else:
                    raise TimeoutError("coordinator unavailable")
                health = cli("health")
                assert health["instance"] == config["instance"] and health["protocol"] == "swarm/4"
                assert health["coordinator"]["generation"] == 1
                yield health["coordinator"]["boot_id"]
                assert proc.poll() is None
            finally:
                if proc.poll() is None:
                    proc.terminate()
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=5)
                    raise

        with runtime() as first:
            rid = submit()
            cli("wait", rid, "20")
            pending = cli("inspect", rid)
            assert pending["state"] == "waiting" and len(pending["attempts"]) == 2
            goal = pending["goal"]
            assert goal["attempts_used"] == 2 and goal["budget"]["max_attempts"] == 3
            (decision,) = goal["decisions"]
            assert decision["status"] == "pending" and decision["task"] == "@integration"
            events = cli("events", rid)
            cursor = events[-1]["seq"]
            assert cursor == pending["event_cursor"]
            save(run=rid, instance=config["instance"], pending_cursor=cursor)

        with runtime() as second:
            assert second != first and submit() == rid and cli("inspect", rid) == pending
            assert cli("events", rid) == events

            def approve():
                cli("decide", rid, decision["id"], "approve", "--key", "soak-approval")

            approve()
            cli("wait", rid, "20")
            done = cli("inspect", rid)
            assert done["state"] == "ready" and done["goal"]["verified"] and not done["goal"]["accepted"]
            assert done["goal"]["attempts_used"] == 3 and done["goal"]["budget"] == goal["budget"]
            assert done["attempts"][:2] == pending["attempts"] and len(done["attempts"]) == 3
            assert done["goal"]["decisions"][0]["status"] == "approved"
            tail = cli("events", rid, str(cursor))
            assert tail and tail[-1]["seq"] == done["event_cursor"] > cursor
            save(boots=[first, second], attempts_used=[2, 2, 3], final_cursor=done["event_cursor"])

            def check():
                assert fingerprint(exe) == expected
                health = cli("health")
                assert health["instance"] == config["instance"] and health["coordinator"]["boot_id"] == second
                assert cli("inspect", rid) == done

            observe(check, save, duration, period=period)
            approve()
            assert submit() == rid and [r["id"] for r in cli("list")] == [rid]
            check()
            assert cli("events", rid) == events + tail
            evidence = cli("evidence", rid)
            assert evidence["schema"] == "swarm/4" and evidence["run_id"] == rid
            assert evidence["delivery_hash"] == done["goal"]["delivery_hash"]
            assert evidence["configured_checks_passed"] and evidence["calls"] == []
            assert not run("git", "status", "--porcelain").stdout
            delivery = Path(done["delivery"]).resolve(strict=True)
            assert delivery.is_relative_to(state.parent / "trees")
            assert run(sys.executable, "-B", delivery / "verify.py").stdout.strip() == "3 checks passed"
            save(model_requests=0, duplicate_suppressed=True, original_clean=True, checks_replayed=True)
    assert not state.parent.exists()


def publish(root, record):
    record["updated"] = time.time()
    tmp = root / "report.part"
    tmp.write_text(json.dumps(record))
    tmp.replace(root / "report.json")


def supervise(root, exe, demo):
    record = json.loads((root / "report.json").read_text())

    def save(**changes):
        record.update(changes)
        publish(root, record)

    try:
        save(state="running")
        exercise(exe, record["sha256"], demo, save)
        save(state="passed", cleanup=True)
    except BaseException as e:
        save(state="failed", failure=type(e).__name__)
        raise


def remote(tag, release, expected, script):
    assert __debug__ and sys.platform == "linux" and os.getuid() != 0
    assert re.fullmatch("[0-9a-f]{32}", tag) and re.fullmatch("[0-9a-f]{7,40}", release)
    os.umask(0o077)
    root = Path("/tmp") / ("swarm-soak-" + tag)
    exe = Path.home() / ".local/opt/swarm" / release / "swarmctl"
    unit = root.name + ".service"
    if script is not None:
        assert fingerprint(exe) == expected
        root.mkdir(mode=0o700)
        publish(root, dict(id=tag, release=release, sha256=expected, state="starting", duration=DAY))
        harness = root / "monitor.py"
        harness.write_text(script)
        subprocess.run(
            [
                "systemd-run", "--user", "--quiet", "--collect", "--service-type=exec", "--unit=" + unit,
                "-p", "RuntimeMaxSec=" + str(DAY + 300), "-p", "TimeoutStopSec=20", "-p", "UMask=0077",
                "-p", "WorkingDirectory=" + str(root), "/usr/bin/env", "-i", "PATH=/usr/bin:/bin",
                "HOME=" + str(root), "TMPDIR=" + str(root), "/usr/bin/python3", "-I", "-B", harness, exe,
            ],
            check=True, timeout=12,
        )
    assert root.resolve(strict=True) == root and root.stat().st_uid == os.getuid()
    assert (root / "report.json").resolve(strict=True) == root / "report.json"
    record = json.loads((root / "report.json").read_text())
    assert (record["id"], record["release"], record["sha256"]) == (tag, release, expected)
    active = subprocess.run(
        ["systemctl", "--user", "is-active", unit], capture_output=True, text=True, timeout=8
    ).stdout.strip()
    record["unit_state"] = active
    if record["state"] in ("starting", "running"):
        if active not in ("active", "activating") or abs(time.time() - record["updated"]) > MAX_GAP:
            record["state"] = "interrupted"
    if record["state"] == "passed":
        assert record["duration"] == DAY and record["elapsed_seconds"] >= DAY
        assert record["peak_gap_seconds"] <= MAX_GAP and record["cleanup"]
    return record


def main():
    import inspect
    import fixture
    import studio_demo
    from studio_service import ssh, validate

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", required=True)
    parser.add_argument("--release", required=True)
    parser.add_argument("--peer-sha256", required=True)
    choice = parser.add_mutually_exclusive_group(required=True)
    choice.add_argument("--start", action="store_true")
    choice.add_argument("--status", metavar="ID")
    args = parser.parse_args()
    validate("status", args.release, args.peer_sha256)
    if not __debug__ or (args.status is not None and not re.fullmatch("[0-9a-f]{32}", args.status)):
        parser.error("require assertions and a valid soak ID")
    source = Path(__file__).read_text()
    tag = args.status or secrets.token_hex(16)
    script = None
    if args.start:
        print("Soak ID:", tag, file=sys.stderr, flush=True)
        script = "MONITOR=True\n" + source + "\n" + f"PROGRAMS={studio_demo.PROGRAMS!r}\nVERIFY={studio_demo.VERIFY!r}\n"
        script += "\n".join(inspect.getsource(f) for f in (
            fixture.without_provider_keys, fixture.git_env, fixture.fixture_env, studio_demo.demo_instance
        ))
        script += "\nPath(__file__).unlink()\nsupervise(Path.cwd(), Path(sys.argv[1]), demo_instance)\n"
    code = f"SOAK={(tag, args.release, args.peer_sha256, script)!r}\n" + source
    report = json.loads(subprocess.check_output(ssh(args.host), input=code, text=True, timeout=25))
    print(json.dumps(report, indent=2))
    if report["state"] not in ("starting", "running", "passed"):
        raise SystemExit(1)


if __name__ == "__main__":
    if "SOAK" in globals():
        print(json.dumps(remote(*SOAK)))
    elif "MONITOR" not in globals():
        main()
