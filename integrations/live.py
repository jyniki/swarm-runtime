#!/usr/bin/env python3
"""Opt-in, bounded live model check on an isolated synthetic Git repository."""

import argparse
import hashlib
import json
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path

from fixture import binary, demo_providers, fixture_env
from interval_demo import (
    ACCEPTANCE, GOAL, REPAIR_CHECK, VERIFY, check_failure, verify_demo_writes, verify_evidence, verify_routes,
)
import stability_gate


def prepare(exe, root, client, *, repair=False, question=False):
    repo = root / "demo"
    repo.mkdir()
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    state = root / "state"
    providers, keys = demo_providers(Path.home())
    env = fixture_env(root, state, port, live=True)

    def run(*args, data=None, timeout=35):
        return subprocess.check_output(
            args, cwd=repo, env=env | keys if args[:2] == (exe, "route-check") else env, input=data, text=True, timeout=timeout
        ).strip()

    def ctl(*args, data=None):
        return json.loads(run(exe, *args, data=data))

    run("git", "init", "-q")
    (repo / "verify.py").write_text(
        VERIFY.replace("print('verified')", REPAIR_CHECK + "print('verified')")
        if repair
        else VERIFY
    )
    run("git", "add", "verify.py")
    run(
        "git",
        "-c",
        "user.name=Demo",
        "-c",
        "user.email=demo@example.invalid",
        "-c",
        "commit.gpgsign=false",
        "commit",
        "-qm",
        "interval demo",
    )
    run(exe, "init", "--project", repo)
    cf = state / "config.json"
    cfg = json.loads(cf.read_text())
    cfg.update(
        providers=providers, roots=[],
        worktrees=str(root / "trees"),
        workspace="git",
        checks={
            "verify": [
                sys.executable,
                "-I",
                "-B",
                "-c",
                "import sys,runpy;sys.path.insert(0,'.');runpy.run_path('verify.py')",
            ]
        },
        project_checks={"demo": ["verify"]},
        require_checks=True,
        jcode_tools="write",
        max_inference_requests=28 if repair else (20 if question else 16),
        max_tasks=2,
        max_attempts=9 if repair else 5,
        parallel=2,
        write_slots=2,
        max_run_seconds=210,
        timeout_seconds=100,
    )
    cf.write_text(json.dumps(cfg))
    if client:
        run(exe, client, "grant", "demo", "--control", *(["--questions"] if question else []))
    status = ctl("route-check")
    assert status["route_available"]
    return ctl, run, env | keys, status["routing"]


@contextmanager
def coordinator(exe, root, env):
    port = int(env["SWARM_ADDR"].rsplit(":", 1)[1])
    proc = subprocess.Popen(
        [exe, "serve"], cwd=root, env=env, stderr=subprocess.DEVNULL
    )
    try:
        for _ in range(100):
            if proc.poll() is not None:
                raise RuntimeError("service stopped")
            try:
                with socket.create_connection(("127.0.0.1", port), 0.2):
                    break
            except OSError:
                time.sleep(0.05)
        else:
            raise TimeoutError("service unavailable")
        yield proc
    finally:
        if proc.poll() is None:
            proc.terminate()
        proc.wait(timeout=30)


@contextmanager
def service(exe, root, client, *, repair=False, question=False):
    prepared = prepare(exe, root, client, repair=repair, question=question)
    with coordinator(exe, root, prepared[2]):
        ctl, run, env, policy = prepared
        yield ctl, run, {k:v for k,v in env.items() if not (k.startswith('SWARM_') and k.endswith('_KEY'))}, policy


def exercise(exe, destination, *, entry="cli", studio=None, multica=None, question=False):
    if question and entry != "studio":
        raise ValueError("question requires isolated Studio")
    repair = entry == "repair"
    destination.mkdir(mode=0o700, parents=True, exist_ok=False)
    gateway = destination / "gateway"
    receipt = stability_gate.local_gateway(exe, gateway, entry)
    with tempfile.TemporaryDirectory(prefix="swarm-studio-live-") as tmp:
        root = Path(tmp).resolve()
        with service(
            exe,
            root,
            entry if entry in ("studio", "multica", "orca") else None,
            repair=repair, question=question,
        ) as (ctl, run, env, policy):
            stability_gate.verify_local_gateway(exe, gateway, receipt, policy)
            task_limit = json.loads((root / "state/config.json").read_text())["max_tasks"]
            client_ok = True

            def submit(fn, *args, **kw):
                nonlocal client_ok
                try:
                    return fn(*args, **kw)
                except (Exception, SystemExit) as exc:
                    rows = ctl("list")
                    if len(rows) != 1:
                        raise
                    client_ok = False
                    print(
                        "host failed after submission:",
                        type(exc).__name__,
                        str(exc)[:120] if fn.__name__ == "submit_t3" else "",
                        flush=True,
                    )
                    return rows[0]["id"]

            if entry == "studio":
                hostenv = {
                    k: env[k]
                    for k in (
                        "PATH",
                        "HOME",
                        "SWARM_HOME",
                        "TMPDIR",
                        "USER",
                        "DEVELOPER_DIR",
                        "SDKROOT",
                    )
                    if k in env
                }
                hostenv.update(
                    STUDIO_TEST_ADDRESS=env["SWARM_ADDR"],
                    STUDIO_TEST_MODE="live",
                    STUDIO_TEST_GOAL=GOAL,
                    STUDIO_TEST_QUESTION="1" if question else "0",
                )
                bridge = subprocess.run(
                    ["swift", "test", "--filter", "BridgeTests"], check=False, env=hostenv,
                    cwd=studio, timeout=340, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                )
                print(bridge.stdout, flush=True)
                client_ok = bridge.returncode == 0 and (
                    not question or "Studio live question: check:verify, one answer, unchanged attempts" in bridge.stdout
                )
                (rid,) = [r["id"] for r in ctl("list")]
            elif entry == "t3":
                from model_chain_t3 import submit_t3

                local = {k: env[k] for k in ["PATH", "SWARM_HOME", "SWARM_ADDR"]}
                local.update(
                    HOME=str(root),
                    XDG_CONFIG_HOME=str(root / "cfg"),
                    GIT_CONFIG_GLOBAL="/dev/null",
                    GIT_CONFIG_NOSYSTEM="1",
                )
                rid = submit(submit_t3, exe, ctl, local, root, goal=GOAL)
            elif entry == "orca":
                from model_chain_orca import submit_orca

                rid = submit(submit_orca, exe, ctl, env, root, goal=GOAL)
            elif entry == "multica":
                rid = submit(multica, ctl, env, root)
            else:
                rid = ctl(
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
                    ACCEPTANCE,
                    GOAL
                    + (
                        " Also implement additional requirements if reported in verify.py failure output."
                        if repair
                        else ""
                    ),
                )["id"]
            print("Live Run:", rid, flush=True)
            for _ in range(450):
                row = ctl("inspect", rid)
                if row["state"] in (
                    "ready",
                    "blocked",
                    "cancelled",
                    "paused",
                    "waiting",
                ) and not any(a["status"] == "running" for a in row["attempts"]):
                    break
                time.sleep(0.5)
            else:
                raise TimeoutError("live run deadline")
            evidence = ctl("evidence", rid)
            attempts = row["attempts"]
            workers = [
                a for a in attempts if a["kind"] == "worker" and a["status"] == "done"
            ]
            counts = [
                len(ctl("list")),
                len(workers),
                sum(a["kind"] == "integration" for a in attempts),
            ]
            summary = {
                "binary_sha256": hashlib.sha256(Path(exe).read_bytes()).hexdigest(),
                "gateway_summary_sha256": receipt["files"]["summary.json"],
                "gateway_rechecked": False,
                "entry": entry,
                "client_ok": client_ok,
                "side_question_verified": client_ok if question else None,
                "synthetic_host_identity": entry == "orca",
                "models": "live",
                "policy": policy,
                "counts": counts,
                "verified": row["goal"]["verified"],
                "attempts": [(a["kind"], a["status"]) for a in attempts],
                "worker_write_calls": [a["result"].get("jcode_write_calls") for a in workers],
                "failed_checks": [
                    {"revision": a["revision"], "check": label}
                    for a in attempts if (label := check_failure(a)) is not None
                ],
                "plans": [
                    {
                        "revision": a["revision"],
                        "status": a["status"],
                        "max_tasks": task_limit,
                        "task_count": len(a["result"].get("plan", [])) if a["result"].get("passed") else None,
                    }
                    for a in attempts if a["kind"] == "plan"
                ],
                "evidence": evidence,
                "source_clean": not run("git", "status", "--porcelain"),
            }
            (destination / "evidence.json").write_text(
                json.dumps(summary, indent=2) + "\n"
            )
            print(row["state"], counts, summary["attempts"], flush=True)
            if row["state"] != "ready":
                print("Failed checks:", summary["failed_checks"], flush=True)
                print(
                    "Failure detail:",
                    [
                        (
                            a["kind"],
                            a.get("error", "")[:120].replace(str(root), "<demo>"),
                        )
                        for a in attempts
                        if a["status"] != "done"
                    ],
                )
                print(
                    "Stop:",
                    row.get("reason", "")[:280].replace(str(root), "<demo>"),
                    file=sys.stderr,
                )
                raise SystemExit(1)
            assert summary["verified"] and summary["source_clean"]
            if repair:
                assert (
                    counts == [1, 4, 2]
                    and row["revision"] == 2
                    and row["goal"]["repairs"] == 1
                )
                failed, passed = [a for a in attempts if a["kind"] == "integration"]
                assert (
                    failed["status"] == "superseded"
                    and failed["failure_class"] == "check_failed"
                )
                assert "Correction required" in failed["result"]["text"]
                assert passed["status"] == "done" and passed["revision"] == 2
                assert all(e["revision"] == 2 for e in row["goal"]["evidence"])
                summary["repairs_log"] = row["goal"]["repairs_log"]
            else:
                assert counts == [1, 2, 1] and len(attempts) == 5
            for revision in range(1, row["revision"] + 1):
                batch = [a for a in workers if a["revision"] == revision]
                verify_demo_writes(batch)
                assert len(batch) == 2 and max(a["started"] for a in batch) < min(
                    a["ended"] for a in batch
                )
            work = Path(row["delivery"])
            assert work.is_relative_to(root / "trees")
            patch = subprocess.check_output(
                [
                    "git",
                    "diff",
                    "--no-ext-diff",
                    "--no-textconv",
                    "--no-renames",
                    "--cached",
                    "--binary",
                    "--full-index",
                    row["request"]["base"],
                    "--",
                ],
                cwd=work,
                env=env,
            )
            sha = hashlib.sha256(patch).hexdigest()
            assert sha == row["goal"]["delivery_hash"]
            (destination / "delivery.patch").write_bytes(patch)
            for file in ("verify.py", "intervals.py", "serialize.py"):
                (destination / file).write_bytes((work / file).read_bytes())
            assert run(sys.executable, "-B", destination / "verify.py") == "verified"
            verify_evidence(row, evidence)
            summary.update(
                delivery_hash=sha,
                checks_replayed=True,
                parallel=True,
                verified_routes=False,
            )
            try:
                verify_routes(attempts, evidence["calls"], policy)
                summary["verified_routes"] = True
                stability_gate.verify_local_gateway(exe, gateway, receipt, policy)
                summary["gateway_rechecked"] = True
            finally:
                (destination / "evidence.json").write_text(
                    json.dumps(summary, indent=2) + "\n"
                )
            assert client_ok
            print("Verified delivery:", sha)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--execute", action="store_true", required=True)
    parser.add_argument("--bin")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument(
        "--entry", choices=["cli", "studio", "orca", "t3", "repair"], default="cli"
    )
    parser.add_argument("--studio-dir", type=Path)
    parser.add_argument("--question", action="store_true", help="Studio only: one bounded side question")
    args = parser.parse_args()
    if args.entry == "studio" and not args.studio_dir:
        parser.error("Studio requires --studio-dir")
    if not __debug__:
        parser.error("assertions required")
    exercise(
        binary(args.bin),
        args.output.resolve(),
        entry=args.entry,
        studio=args.studio_dir, question=args.question,
    )
