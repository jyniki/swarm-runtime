#!/usr/bin/env python3
"""Verify a pinned Linux coordinator in a non-login systemd user unit. Default: no generation."""

import argparse
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import time


def wait_for(predicate, seconds):
    end = time.monotonic() + seconds
    while not predicate():
        if time.monotonic() >= end:
            raise TimeoutError("demo deadline exceeded")
        time.sleep(0.1)


def publish(path, record):
    staging = path.with_suffix(".part")
    staging.write_text(json.dumps(record))
    staging.replace(path)


def host_service(root, exe, expected, service):
    # Executed inside the user manager, without a login shell, SSH env or operator CLI settings.
    try:
        if hashlib.sha256(exe.read_bytes()).hexdigest() != expected:
            raise ValueError("wrong release")
        tools = {}
        for name in ("codex", "node", "magpie", "jcode", "git"):
            tools[name] = (
                subprocess.check_output([name, "--version"], text=True, timeout=8)
                .strip()
                .splitlines()[0][:96]
            )
        with service(exe, root, None) as (ctl, _, env, policy):
            health = ctl("health")
            assert health["protocol"] == "swarm/2" and health["coordinator"]["generation"] == 1
            publish(
                root / "ready.json",
                dict(
                    instance=health["instance"],
                    coordinator=health["coordinator"],
                    address=env["SWARM_ADDR"],
                    tools=tools,
                    policy=policy,
                    sha256=expected,
                ),
            )
            wait_for((root / "stop").exists, 275)
    except Exception as e:
        publish(root / "failed.json", dict(failure=type(e).__name__))
        raise
    finally:
        if not root.is_symlink() and root.stat().st_uid == os.getuid():
            shutil.rmtree(root)


def client(root, exe, ready):
    env = dict(
        PATH="/usr/bin:/bin",
        HOME=str(root),
        SWARM_HOME=str(root / "state"),
        SWARM_ADDR=ready["address"],
        GIT_CONFIG_NOSYSTEM="1",
        GIT_CONFIG_GLOBAL="/dev/null",
    )

    def ctl(*args):
        result = subprocess.run(
            [exe, *args], env=env, cwd=root / "demo", capture_output=True, text=True, timeout=12
        )
        if result.returncode:
            raise RuntimeError("Runtime command failed: " + args[0])
        return json.loads(result.stdout)

    health = ctl("health")
    assert (health["instance"], health["coordinator"]) == (ready["instance"], ready["coordinator"])
    return ctl, env


def submit(ctl):
    return ctl(
        "run",
        "--project",
        "demo",
        "--mode",
        "local",
        "--key",
        "live-once",
        "--scope",
        "intervals.py,serialize.py",
        "--protected",
        "verify.py",
        "--acceptance",
        "All verify.py checks pass, only two requested files change.",
        globals()["GOAL"],
    )["id"]


def finish(root, exe, ready, session):
    observed = time.time_ns()
    ctl, env = client(root, exe, ready)
    rid = session["run"]
    row = ctl("inspect", rid)
    if row["state"] not in ("ready", "blocked", "cancelled", "paused", "waiting") or any(
        a["status"] == "running" for a in row["attempts"]
    ):
        return None
    attempts = row["attempts"]
    evidence = ctl("evidence", rid)
    result = dict(
        run=rid,
        state=row["state"],
        evidence=evidence,
        observed_ns=observed,
        attempts=[
            {k: a.get(k) for k in ("kind", "status", "started", "ended", "failure_class", "id")}
            for a in attempts
        ],
    )
    if row["state"] != "ready":
        return result
    assert [x["id"] for x in ctl("list")] == [rid]
    workers = [a for a in attempts if a["kind"] == "worker"]
    assert (
        len(workers) == 2
        and len(attempts) == 5
        and sum(a["kind"] == "integration" for a in attempts) == 1
    )
    assert all(a["status"] == "done" for a in attempts)

    def stamp(a, key):
        # Linux Python 3.10 only accepts three or six fractional digits.
        base, fraction = (a[key].removesuffix("Z") + ".").split(".")[:2]
        assert a[key].endswith("Z")
        return int(datetime.fromisoformat(base + "+00:00").timestamp()) * 10**9 + int(
            fraction.ljust(9, "0")
        )

    start = min(stamp(a, "started") for a in workers)
    assert max(stamp(a, "started") for a in workers) < min(stamp(a, "ended") for a in workers)
    assert (
        row["goal"]["verified"] and not row["goal"]["accepted"] and evidence["configured_checks_passed"]
    )
    assert row["request"]["commander"] == "codex" and row["request"]["mode"] == "local"
    assert submit(ctl) == rid and ctl("inspect", rid) == row
    delivery = Path(row["delivery"]).resolve(strict=True)
    assert (
        delivery.is_relative_to(root / "trees")
        and (delivery / "verify.py").read_text() == globals()["VERIFY"]
    )

    def git(cwd, *args):
        return subprocess.check_output(["git", *args], env=env, cwd=cwd, timeout=10)

    assert not git(root / "demo", "status", "--porcelain")
    assert git(delivery, "diff", "--cached", "--name-only").splitlines() == [
        b"intervals.py",
        b"serialize.py",
    ]
    patch = git(
        delivery,
        "diff",
        "--no-ext-diff",
        "--no-textconv",
        "--no-renames",
        "--cached",
        "--binary",
        "--full-index",
        row["request"]["base"],
        "--",
    )
    assert hashlib.sha256(patch).hexdigest() == row["goal"]["delivery_hash"]
    check = subprocess.run(
        [
            sys.executable,
            "-I",
            "-B",
            "-c",
            "import sys,runpy;sys.path.insert(0,'.');runpy.run_path('verify.py')",
        ],
        env=env,
        cwd=delivery,
        capture_output=True,
        timeout=12,
    )
    assert check.returncode == 0 and check.stdout.strip() == b"verified"
    result.update(
        delivery_hash=row["goal"]["delivery_hash"],
        verified=True,
        accepted=False,
        checks_replayed=True,
        original_clean=True,
        duplicate_suppressed=True,
        parallel=True,
        first_worker_ns=start,
        last_end_ns=max(stamp(a, "ended") for a in attempts),
        cursor=row["event_cursor"],
    )
    return result


def remote(phase, tag, release, expected, node, script):
    assert __debug__ and sys.platform == "linux" and os.getuid() != 0
    assert phase in ("preflight", "start", "finish") and re.fullmatch("[0-9a-f]{32}", tag)
    assert re.fullmatch("[0-9a-f]{7,40}", release) and re.fullmatch("v[0-9]+[.][0-9]+[.][0-9]+", node)
    os.umask(0o077)
    root = Path("/tmp") / ("swarm-live-" + tag)
    home = Path.home()
    exe = home / ".local/opt/swarm" / release / "swarmctl"
    assert exe.resolve(strict=True) == exe and hashlib.sha256(exe.read_bytes()).hexdigest() == expected
    unit = root.name + ".service"

    def loaded():
        return subprocess.check_output(
            ["systemctl", "--user", "show", "-p", "LoadState", "--value", unit], text=True, timeout=5
        ).strip()

    cleanup = True
    if phase != "finish":
        root.mkdir(mode=0o700)
        try:
            harness = root / "harness.py"
            harness.write_text(
                script + "\nhost_service(Path.cwd(), Path(sys.argv[1]),sys.argv[2],service)\n"
            )
            env = dict(
                HOME=str(home),
                PATH=f"{home}/.local/bin:{home}/.nvm/versions/node/{node}/bin:/usr/bin:/bin",
                GIT_CONFIG_NOSYSTEM="1",
                GIT_CONFIG_GLOBAL="/dev/null",
                GIT_TERMINAL_PROMPT="0",
                NO_PROXY="127.0.0.1,localhost",
                LANG="C.UTF-8",
            )
            subprocess.run(
                [
                    "systemd-run",
                    "--user",
                    "--quiet",
                    "--collect",
                    "--service-type=exec",
                    "--unit=" + unit,
                    "-p",
                    "UMask=0077",
                    "-p",
                    "RuntimeMaxSec=340",
                    "-p",
                    "TimeoutStopSec=35",
                    "-p",
                    "WorkingDirectory=" + str(root),
                    "/usr/bin/env",
                    "-i",
                    *(k + "=" + v for k, v in env.items()),
                    "/usr/bin/python3",
                    "-I",
                    "-B",
                    harness,
                    exe,
                    expected,
                ],
                check=True,
                timeout=12,
            )
        except BaseException:
            if loaded() == "not-found" and root.exists():
                shutil.rmtree(root)
            raise
    assert not root.is_symlink() and root.stat().st_uid == os.getuid()
    try:
        wait_for(lambda: (root / "ready.json").exists() or not root.exists(), 35)
        if not root.exists():
            raise RuntimeError("user unit failed before readiness")
        ready = json.loads((root / "ready.json").read_text())
        assert ready["sha256"] == expected and ready["tools"]["node"] == node
        if phase == "preflight":
            ctl, _ = client(root, exe, ready)
            assert ctl("list") in (None, [])
            return dict(**ready, generation_requests=0, cleanup=True)
        if phase == "start":
            ctl, _ = client(root, exe, ready)
            rid = submit(ctl)
            session = dict(
                run=rid,
                instance=ready["instance"],
                cursor=ctl("inspect", rid)["event_cursor"],
                ready_ns=time.time_ns(),
            )
            publish(root / "session.json", session)
            cleanup = False
            return session
        session = json.loads((root / "session.json").read_text())
        assert session["instance"] == ready["instance"]
        result = finish(root, exe, ready, session)
        if result is None:
            cleanup = False
            return dict(pending=True)
        return dict(**result, runtime=ready, cleanup=True)
    finally:
        if cleanup:
            if root.exists():
                (root / "stop").touch()
            wait_for(lambda: not root.exists() and loaded() == "not-found", 40)


def routes_verified(report):
    policy = report["runtime"]["policy"]
    calls = report["evidence"]["calls"]
    # Require attribution for every generation step, including both workers and the review.
    expected = {
        index: "worker" if a["kind"] == "worker" else "controller"
        for index, a in enumerate(report["attempts"], 1)
        if a["kind"] != "integration"
    }
    return (
        report["evidence"]["run_id"] == report["run"]
        and sorted(a["kind"] for a in report["attempts"])
        == ["integration", "plan", "review", "worker", "worker"]
        and {c["attempt_index"] for c in calls} == set(expected)
        and all(
            c["kind"] == expected[c["attempt_index"]]
            and c["http_status"] == 200
            and c["policy_fingerprint"] == policy["policy_fingerprint"]
            and c["sent_model"] == policy[c["kind"]]["expected_model"]
            and c["served_model"] == c["sent_model"].split("/")[-1]
            and c["requested_model"] == policy[c["kind"]]["group"]
            for c in calls
        )
    )


def main():
    import inspect
    import fixture
    import live
    from studio_service import ssh, validate

    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--host", required=True)
    p.add_argument("--release", required=True)
    p.add_argument("--peer-sha256", required=True)
    p.add_argument("--node-version", required=True, help="Installed NVM Node version, e.g. v26.15.0")
    p.add_argument(
        "--execute", action="store_true", help="Run one bounded real-model Demo; incurs provider charges"
    )
    args = p.parse_args()
    if not __debug__ or not re.fullmatch("v[0-9]+[.][0-9]+[.][0-9]+", args.node_version):
        p.error("requires assertions and an explicit Node version")
    validate("status", args.release, args.peer_sha256)
    tag = secrets.token_hex(16)
    host_code = "import hashlib, json, os, shutil, socket, subprocess, sys, time\nfrom pathlib import Path\nfrom contextlib import contextmanager\n"
    host_code += f"VERIFY={live.VERIFY!r}\n"
    host_code += "\n".join(
        inspect.getsource(fn)
        for fn in [fixture.git_env, fixture.fixture_env, live.service, wait_for, publish, host_service]
    )
    source = Path(__file__).read_text()

    def visit(phase):
        params = (
            phase,
            tag,
            args.release,
            args.peer_sha256,
            args.node_version,
            host_code if phase != "finish" else None,
        )
        code = f"DRILL={params!r}\nGOAL={live.GOAL!r}\nVERIFY={live.VERIFY!r}\n" + source
        return json.loads(subprocess.check_output(ssh(args.host), input=code, text=True, timeout=90))

    if not args.execute:
        print(json.dumps(visit("preflight"), indent=2))
        return
    begin = time.monotonic_ns()
    first = visit("start")
    closed = time.monotonic_ns()
    print("Submitted", first["run"], "; disconnected", file=sys.stderr, flush=True)
    time.sleep(54)
    gap = time.monotonic_ns() - closed
    for attempt in range(11):
        report = visit("finish")
        if not report.get("pending"):
            break
        time.sleep(18)
    else:
        raise TimeoutError("run did not finish; unit has a bounded lifetime")
    assert report["run"] == first["run"] and report["runtime"]["instance"] == first["instance"]
    report.update(first_session=first, first_session_ns=closed - begin, client_absent_ns=gap)
    if report["state"] == "ready":
        # Bound the window conservatively using durations, not a Mac-to-Linux clock offset.
        report.update(
            workers_started_offline=closed - begin < report["first_worker_ns"] - first["ready_ns"] < gap,
            delivered_offline=attempt == 0 and report["last_end_ns"] - first["ready_ns"] < gap,
            routes_verified=routes_verified(report),
        )
    print(json.dumps(report, indent=2), flush=True)
    if not all(
        report.get(k)
        for k in ("verified", "workers_started_offline", "delivered_offline", "routes_verified")
    ):
        raise SystemExit("not a passing offline sample")


if __name__ == "__main__":
    if "DRILL" in globals():
        print(json.dumps(remote(*globals()["DRILL"])))
    else:
        main()
