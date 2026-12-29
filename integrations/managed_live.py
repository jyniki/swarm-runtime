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

if "DRILL" not in globals():
    from interval_demo import GOAL, VERIFY, verify_demo_writes, verify_evidence, verify_routes
    from live import ProviderConfigError, coordinator, demo_limits, offline_route, prepare, provider_readiness
    from fixture import provider_arguments, without_provider_keys


WINDOWS = (54, 120, 300)
CLOCK_TOLERANCE_NS = 250_000_000


def lifetimes(window):
    if window not in WINDOWS:
        raise ValueError("unsupported offline window")
    # Leave the Run's own budget unchanged. Reserve the full first SSH deadline,
    # then the observation window or Run deadline, then verification/cleanup.
    watchdog = 90 + max(210, window) + 90
    return watchdog, watchdog + 35 + 40  # service startup and stop grace


def clock_offset():
    return time.time_ns() - time.monotonic_ns()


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


def inspect_tools(node):
    tools, errors = {}, {}
    for name in ("node", "codex", "jcode", "git"):
        try:
            version = subprocess.check_output(
                [name, "--version"], env=without_provider_keys(), text=True, timeout=5, stderr=subprocess.DEVNULL
            ).strip().splitlines()[0][:96]
        except FileNotFoundError:
            errors[name] = "missing"
        except (OSError, subprocess.SubprocessError, UnicodeError, IndexError):
            errors[name] = "unavailable"
        else:
            if name == "node" and version != node:
                errors[name] = "version_mismatch"
            else:
                tools[name] = version
    return tools, errors


def host_service(root, exe, expected, prepare, watchdog, restart, key_sources, node):
    # Executed inside the user manager, without a login shell, SSH env or operator CLI settings.
    try:
        if hashlib.sha256(exe.read_bytes()).hexdigest() != expected:
            raise ValueError("wrong release")
        tools, errors = inspect_tools(node)
        report = provider_readiness(exe, key_sources)

        def blocked():
            report.update(check='managed-preflight', ready=False, tool_errors=errors, runs=0, generation_requests=0)
            publish(root / "blocked.json", dict(report, sha256=expected))
            wait_for(lambda: (root / "stop").exists(), 40)

        if errors or report['missing_keys'] or report['invalid_keys'] or report['providers'] != 'valid':
            return blocked()
        try:
            ctl, _, env, policy = prepare(exe, root, None, key_sources=key_sources)
        except ProviderConfigError:
            report['providers'] = 'changed'
            return blocked()
        if policy['policy_fingerprint'] != report['policy_fingerprint']:
            report['providers'] = 'changed'
            return blocked()
        offset = clock_offset()
        deadline = time.monotonic() + watchdog
        for cycle in range(2):
            if hashlib.sha256(exe.read_bytes()).hexdigest() != expected:
                raise ValueError("release changed")
            with coordinator(exe, root, env, provider_arguments(key_sources)) as proc:
                health = ctl("health")
                assert health["protocol"] == "swarm/6" and health["coordinator"]["generation"] == 1
                publish(
                    root / ("restarted.json" if cycle else "ready.json"),
                    dict(
                        instance=health["instance"],
                        coordinator=health["coordinator"],
                        address=env["SWARM_ADDR"],
                        tools=tools,
                        key_sources=key_sources,
                        policy=policy,
                        sha256=expected,
                    ),
                )

                def interrupted():
                    # Sample only the clock, never poll the Runtime for the client.
                    if abs(clock_offset() - offset) > CLOCK_TOLERANCE_NS:
                        (root / "clock-changed").touch(exist_ok=True)
                    return (root / "stop").exists() or (
                        restart and not cycle and (root / "restart").exists()
                    )

                wait_for(interrupted, deadline - time.monotonic())
                if (root / "stop").exists():
                    return
                assert proc.poll() is None
                proc.kill()
                assert proc.wait(timeout=5) == -9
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


def submit(ctl, restart=False):
    return ctl(
        "run",
        "--project",
        "demo",
        "--mode",
        "local",
        "--autonomy",
        "L2" if restart else "L3",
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


def verify_restart(before, after):
    first, second = before["coordinator"], after["coordinator"]
    assert before["instance"] == after["instance"]
    assert first["owner"] == second["owner"] == "local"
    assert first["generation"] == second["generation"] == 1
    assert first["boot_id"] and second["boot_id"] and first["boot_id"] != second["boot_id"]


def restart_coordinator(root, exe, ready):
    (root / "restart").touch(exist_ok=False)
    marker = root / "restarted.json"
    wait_for(lambda: marker.exists() or not root.exists(), 15)
    after = json.loads(marker.read_text())
    verify_restart(ready, after)
    assert all(after[k] == ready[k] for k in ("address", "sha256", "policy", "tools", "key_sources"))
    return after, client(root, exe, after)[0]


def checkpoint(ctl, rid):
    return {op: ctl(op, rid) for op in ("inspect", "events", "evidence")}


def pending_decision(rid, snapshot):
    row = snapshot["inspect"]
    assert row["id"] == rid and row["state"] == "waiting"
    assert row["request"]["project"] == "demo" and row["request"]["goal"] == globals()["GOAL"]
    assert row["goal"]["autonomy"] == "L2" and row["goal"]["attempts_used"] == 3
    assert [a["kind"] for a in row["attempts"]] == ["plan", "worker", "worker"]
    assert all(a["status"] == "done" for a in row["attempts"])
    assert {c["attempt_index"] for c in snapshot["evidence"]["calls"]} == {1, 2, 3}
    assert snapshot["events"][-1]["seq"] == row["event_cursor"]
    decision, = row["goal"]["decisions"]
    assert decision["task"] == "@integration" and decision["status"] == "pending"
    return decision["id"]


def resume_milestone(rid, before, ctl):
    decision = pending_decision(rid, before)
    assert checkpoint(ctl, rid) == before
    ctl("decide", rid, decision, "approve", "--key", "demo-approval")


def finish(root, exe, ready, session):
    observed = time.time_ns()
    elapsed = time.monotonic_ns() - session["ready_mono_ns"]
    ctl, env = client(root, exe, ready)
    rid = session["run"]
    row = ctl("inspect", rid)
    assert row["id"] == rid and row["event_cursor"] >= session["cursor"]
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
        worker_write_calls=[a["result"].get("jcode_write_calls") for a in attempts if a["kind"] == "worker"],
        observed_ns=observed,
        elapsed_ns=elapsed,
        clock_stable=(
            elapsed > 0
            and abs(observed - session["ready_ns"] - elapsed) <= CLOCK_TOLERANCE_NS
            and not (root / "clock-changed").exists()
        ),
        attempts=[
            {k: a.get(k) for k in ("kind", "node", "status", "started", "ended", "failure_class", "id")}
            for a in attempts
        ],
    )
    if row["state"] != "ready":
        return result
    verify_evidence(row, evidence)
    verify_demo_writes(a for a in attempts if a["kind"] == "worker")
    assert row["event_cursor"] > session["cursor"]
    assert [x["id"] for x in ctl("list")] == [rid]
    assert len({a["id"] for a in attempts}) == 5
    assert [a["kind"] for a in attempts] == ["plan", "worker", "worker", "integration", "review"]
    assert all(a["status"] == "done" for a in attempts)

    def stamp(a, key):
        # Linux Python 3.10 only accepts three or six fractional digits.
        base, fraction = (a[key].removesuffix("Z") + ".").split(".")[:2]
        assert a[key].endswith("Z")
        return int(datetime.fromisoformat(base + "+00:00").timestamp()) * 10**9 + int(
            fraction.ljust(9, "0")
        )

    starts = [stamp(a, "started") for a in attempts]
    ends = [stamp(a, "ended") for a in attempts]
    assert all(s <= e for s, e in zip(starts, ends))
    assert ends[0] <= min(starts[1:3]) and max(starts[1:3]) < min(ends[1:3])
    assert max(ends[1:3]) <= starts[3] and ends[3] <= starts[4]
    assert (
        row["goal"]["verified"] and not row["goal"]["accepted"] and evidence["configured_checks_passed"]
    )
    assert row["request"]["commander"] == "codex" and row["request"]["mode"] == "local"
    restart = session.get("restart")
    if restart:
        assert restart["attempt_ids"] == [a["id"] for a in attempts[:3]]
        assert restart["calls_before"] == sum(c["attempt_index"] <= 3 for c in evidence["calls"])
        assert row["goal"]["attempts_used"] == 5 and row["event_cursor"] > restart["cursor"]
        decision, = row["goal"]["decisions"]
        assert decision["id"] == restart["decision"] and decision["status"] == "approved"
        ctl("decide", rid, decision["id"], "approve", "--key", "demo-approval")
        result.update(restart=restart, requests_after=row["inference_requests"])
    assert submit(ctl, bool(restart)) == rid and ctl("inspect", rid) == row
    if restart:
        events = ctl("events", rid, str(restart["cursor"]))
        assert events and events[-1]["seq"] == row["event_cursor"]
        assert all(event["seq"] > restart["cursor"] for event in events)
    assert [x["id"] for x in ctl("list")] == [rid]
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
        plan_end_ns=ends[0],
        first_worker_ns=min(starts[1:3]),
        second_worker_ns=max(starts[1:3]),
        last_end_ns=ends[4],
        cursor=row["event_cursor"],
    )
    return result


def service_program(home, node, script, watchdog, restart, key_sources):
    env = dict(
        HOME=str(home),
        PATH=f"{home}/.local/bin:{home}/.nvm/versions/node/{node}/bin:/usr/bin:/bin",
        GIT_CONFIG_NOSYSTEM="1",
        GIT_CONFIG_GLOBAL="/dev/null",
        GIT_TERMINAL_PROMPT="0",
        NO_PROXY="127.0.0.1,localhost",
        LANG="C.UTF-8",
    )
    selected_names = tuple(sorted({key_sources.get(role, f'SWARM_{role.upper()}_KEY')
                                   for role in ('controller', 'worker')}))
    return (
        script + f"\nservice_env = {env!r}\n"
        + f"for key in {selected_names!r}:\n"
        + "    if key in os.environ: service_env[key] = os.environ[key]\n"
        + "os.environ.clear()\nos.environ.update(service_env)\n"
        + f"host_service(Path.cwd(), Path(sys.argv[1]),sys.argv[2],prepare,{watchdog},{restart!r},{key_sources!r},{node!r})\n"
    )


def remote(phase, tag, release, expected, node, restart, policy_pin, key_sources, script, window):
    watchdog, hard_limit = lifetimes(window)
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
            harness.write_text(service_program(home, node, script, watchdog, restart, key_sources))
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
                    f"RuntimeMaxSec={hard_limit}",
                    "-p",
                    "TimeoutStopSec=35",
                    "-p",
                    "WorkingDirectory=" + str(root),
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
        blocked = root / "blocked.json"
        wait_for(lambda: (root / "ready.json").exists() or blocked.exists() or not root.exists(), 65)
        if blocked.exists():
            report = json.loads(blocked.read_text())
            assert report["sha256"] == expected and report["ready"] is False
            return dict(report, cleanup=True)
        if not root.exists():
            raise RuntimeError("user unit failed before readiness")
        ready = json.loads((root / "ready.json").read_text())
        assert ready["sha256"] == expected and ready["tools"]["node"] == node
        if ready["key_sources"] != key_sources:
            raise RuntimeError("remote provider source changed")
        if phase == "preflight":
            ctl, _ = client(root, exe, ready)
            assert ctl("list") in (None, [])
            if restart:
                after, restored = restart_coordinator(root, exe, ready)
                assert restored("list") in (None, [])
                ready["restarted"] = after["coordinator"]
            return dict(**ready, generation_requests=0, cleanup=True)
        if (ready['policy']['policy_fingerprint'], ready['tools']) != policy_pin:
            raise RuntimeError('remote policy or tools changed after preflight')
        if phase == "start":
            ctl, _ = client(root, exe, ready)
            rid = submit(ctl, restart)
            session = dict(
                run=rid,
                instance=ready["instance"],
                cursor=ctl("inspect", rid)["event_cursor"],
                ready_ns=time.time_ns(),
                ready_mono_ns=time.monotonic_ns(),
            )
            publish(root / "session.json", session)
            cleanup = False
            return session
        session = json.loads((root / "session.json").read_text())
        assert session["instance"] == ready["instance"]
        if restart:
            rid = session["run"]
            if "restart" in session:
                ready = json.loads((root / "restarted.json").read_text())
            else:
                ctl, _ = client(root, exe, ready)
                state = ctl("inspect", rid)["state"]
                if state in ("queued", "running"):
                    cleanup = False
                    return dict(pending=True)
                if state == "waiting":
                    before = checkpoint(ctl, rid)
                    decision = pending_decision(rid, before)
                    prior_boot = ready["coordinator"]["boot_id"]
                    ready, ctl = restart_coordinator(root, exe, ready)
                    resume_milestone(rid, before, ctl)
                    row = before["inspect"]
                    session["restart"] = dict(
                        prior_boot=prior_boot, decision=decision, cursor=row["event_cursor"],
                        requests_before=row["inference_requests"], calls_before=len(before["evidence"]["calls"]),
                        attempt_ids=[a["id"] for a in row["attempts"]],
                    )
                    publish(root / "session.json", session)
                    cleanup = False
                    return dict(pending=True)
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
    try:
        verify_routes(report["attempts"], calls, policy)
    except (AssertionError, AttributeError, KeyError, TypeError, ValueError):
        return False
    return (
        report["evidence"].get("schema") == "swarm/6"
        and report["evidence"]["run_id"] == report["run"]
        and sorted(a["kind"] for a in report["attempts"])
        == ["integration", "plan", "review", "worker", "worker"]
    )


def assess_offline(report, first, first_duration, gap, window, reconnect_index):
    assert report["run"] == first["run"] and report["runtime"]["instance"] == first["instance"]
    ready = reconnect_index == 0 and report["state"] == "ready"
    report.update(
        first_session=first, first_session_ns=first_duration, client_absent_ns=gap,
        offline_seconds=window, first_reconnect_ready=ready, reconnect_count=reconnect_index + 1,
    )
    if report["state"] == "ready":
        # Compare durations, never absolute times from separate hosts. Do not
        # credit extra delay from SSH setup, slow reconnection or a sleeping Mac.
        lower = first["ready_ns"] + first_duration + CLOCK_TOLERANCE_NS
        upper = first["ready_ns"] + window * 10**9 - CLOCK_TOLERANCE_NS
        valid = (
            report["clock_stable"] and gap >= window * 10**9
            and report["elapsed_ns"] + CLOCK_TOLERANCE_NS >= gap
        )
        report.update(
            plan_finished_offline=valid and lower < report["plan_end_ns"] < upper,
            workers_started_offline=(
                valid and lower < report["first_worker_ns"] <= report["second_worker_ns"] < upper
            ),
            delivered_offline=valid and ready and lower < report["last_end_ns"] < upper,
            routes_verified=routes_verified(report),
        )
    return all(
        report.get(k)
        for k in (
            "verified", "workers_started_offline", "delivered_offline", "routes_verified",
            "duplicate_suppressed", "original_clean", "checks_replayed", "cleanup",
        )
    )


def assess_restart(report):
    restart = report.get("restart")
    if not restart or report["state"] != "ready":
        return False
    return (
        restart["prior_boot"] != report["runtime"]["coordinator"]["boot_id"]
        and restart["requests_before"] == restart["calls_before"]
        and restart["requests_before"] < report["requests_after"] <= 16
        and report["requests_after"] == len(report["evidence"]["calls"])
        and all(report.get(k) for k in (
            "verified", "workers_started_offline", "routes_verified", "parallel",
            "duplicate_suppressed", "original_clean", "checks_replayed", "cleanup",
        ))
    )


def main(argv=None, *, candidate=None):
    import inspect
    import fixture
    from studio_service import ssh, validate

    p = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    fixture.add_source_options(p)
    p.add_argument("--host", required=True)
    p.add_argument(
        "--offline-seconds", choices=WINDOWS, type=int, default=54,
        help="Observation window after closing SSH (default: 54); does not extend Run budget",
    )
    p.add_argument("--release", required=True)
    p.add_argument("--peer-sha256", required=True)
    p.add_argument("--node-version", required=True, help="Installed NVM Node version, e.g. v26.15.0")
    p.add_argument(
        "--restart-at-approval", action="store_true",
        help="Crash only the isolated coordinator, compare original L2 checkpoint and approve the Demo integration",
    )
    args = p.parse_args(argv)
    sources = fixture.selected_sources(p, args)
    if candidate is not None and candidate["key_sources"] != sources:
        raise RuntimeError("key source changed before SSH")
    if args.restart_at_approval and args.offline_seconds == 300:
        p.error("approval must precede the 210-second Demo deadline")
    if not __debug__ or not re.fullmatch("v[0-9]+[.][0-9]+[.][0-9]+", args.node_version):
        p.error("requires assertions and an explicit Node version")
    validate("status", args.release, args.peer_sha256)
    if candidate is not None and (args.release != candidate['head'][:7] or args.peer_sha256 != candidate['linux']):
        raise RuntimeError('remote candidate changed before SSH')
    tag = secrets.token_hex(16)
    host_code = "import hashlib, json, os, re, shutil, socket, subprocess, sys, tempfile, time\nfrom pathlib import Path\nfrom contextlib import contextmanager\n"
    host_code += f"VERIFY={VERIFY!r}\nCLOCK_TOLERANCE_NS={CLOCK_TOLERANCE_NS}\n"
    host_code += "\n".join(
        inspect.getsource(fn)
        for fn in [
            ProviderConfigError, fixture.without_provider_keys, fixture.git_env, fixture.fixture_env, fixture.demo_keys, fixture.demo_providers, demo_limits, provider_arguments, prepare, coordinator,
            offline_route, provider_readiness, inspect_tools, wait_for, publish, clock_offset, host_service
        ]
    )
    validators = (verify_demo_writes, verify_evidence, verify_routes)
    source = "\n".join(inspect.getsource(fn) for fn in validators) + "\n" + Path(__file__).read_text()

    def visit(phase):
        params = (
            phase,
            tag,
            args.release,
            args.peer_sha256,
            args.node_version,
            args.restart_at_approval,
            (candidate['policy'], candidate['tools']) if candidate is not None else None,
            sources, host_code if phase != "finish" else None,
            args.offline_seconds,
        )
        code = f"DRILL={params!r}\nGOAL={GOAL!r}\nVERIFY={VERIFY!r}\n" + source
        result = json.loads(subprocess.check_output(ssh(args.host), env=fixture.without_provider_keys(), input=code, text=True, timeout=90))
        if result.get("ready") is False:
            print(json.dumps(result, indent=2), flush=True)
            raise SystemExit(1)
        return result

    if candidate is None:
        print(json.dumps(visit("preflight"), indent=2))
        return
    begin = time.monotonic_ns()
    first = visit("start")
    closed = time.monotonic_ns()
    print("Submitted", first["run"], "; disconnected", file=sys.stderr, flush=True)
    time.sleep(args.offline_seconds)
    gap = time.monotonic_ns() - closed
    for attempt in range(11):
        report = visit("finish")
        if not report.get("pending"):
            break
        if time.monotonic_ns() - closed > 235 * 10**9:
            raise TimeoutError("Run exceeded its completion deadline; unit cleanup is bounded")
        time.sleep(18)
    else:
        raise TimeoutError("run did not finish; unit has a bounded lifetime")
    passed = assess_offline(report, first, closed - begin, gap, args.offline_seconds, attempt)
    if args.restart_at_approval:
        passed = assess_restart(report)
    print(json.dumps(report, indent=2), flush=True)
    if not passed:
        raise SystemExit("not a passing offline sample")


if __name__ == "__main__":
    if "DRILL" in globals():
        print(json.dumps(remote(*globals()["DRILL"])))
    else:
        main()
