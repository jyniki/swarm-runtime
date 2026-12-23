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

from fixture import binary, fixture_env

GOAL = (
    "In exactly two parallel, independent Python tasks, one file per task, "
    "accept a list of signed integer pairs (tuples or two-element lists, possibly mixed) in both functions. "
    "Implement intervals.py: normalize(pairs) requires start < end. Raise ValueError for equal or reversed endpoints "
    "for both pair types, e.g. (1,1), (3,2), [1,1], [3,2]. Sort and merge overlapping and touching half-open intervals. "
    "Always return a list of tuples: [] for empty, [[1,2]] gives [(1,2)], [(2,4),[1,2]] gives [(1,4)]. "
    'Implement serialize.py: serialize(pairs) returns a string joining pairs in input order, e.g. [(-1,2),(5,7)] becomes "-1:2,5:7" with no spaces, [] becomes "". '
    "Each task must include its complete function spec and use write exactly once for its own file. "
    "No imports or other files. Runtime runs verify.py separately. Review the patch, checks and recorded jcode_write_calls."
)
ACCEPTANCE = "All verify.py checks pass, only two requested files change."
VERIFY = """try:
    step = 'imports'
    from intervals import normalize
    from serialize import serialize
    step = 'empty_input'
    assert normalize([])==[] and serialize([])==''
    step = 'single_list_to_tuple'
    assert normalize([[1,2]])==[(1,2)]
    step = 'sort_disjoint_lists'
    assert normalize([[5,7],[-1,2]])==[(-1,2),(5,7)]
    step = 'merge_mixed_pairs'
    assert normalize([(2,4),[1,2],[6,8]])==[(1,4),(6,8)]
    step = 'overlap_and_touch'
    assert normalize([(4,8),(1,2),(1,3),(3,4)])==[(1,8)]
    step = 'serialize_input_order'
    assert serialize([[5,7],(-1,2)])=='5:7,-1:2'
    step = 'serialize_normalized'
    assert serialize(normalize([(1,2),(-4,-1),(4,9),(3,7)]))=='-4:-1,1:2,3:9'
    assert serialize(normalize([(5,8),(2,3),(1,2),(6,9)]))=='1:3,5:9'
    for step, pair in [('reject_reversed_tuple',(3,2)), ('reject_empty_tuple',(1,1)),
                       ('reject_reversed_list',[3,2]), ('reject_empty_list',[1,1])]:
        try: normalize([pair])
        except ValueError: pass
        else: raise AssertionError('invalid interval accepted')
except Exception:
    print('check failed:', step)
    raise
print('verified')
"""


REPAIR_FEEDBACK = "Correction required by verify.py: serialize(pairs, separator=',') must accept the optional keyword separator, used instead of comma between pairs. Preserve all other behavior."
REPAIR_CHECK = f"""try:
    assert serialize([(1,2),(3,4)], separator='|')=='1:2|3:4'
except (TypeError, AssertionError):
    print({REPAIR_FEEDBACK!r})
    raise
"""


def prepare(exe, root, client, *, repair=False, question=False):
    repo = root / "demo"
    repo.mkdir()
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    state = root / "state"
    env = fixture_env(root, state, port, live=True)

    def run(*args, data=None, timeout=35):
        return subprocess.check_output(
            args, cwd=repo, env=env, input=data, text=True, timeout=timeout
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
        roots=[],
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
    return ctl, run, env, status["routing"]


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
        yield prepared


def verify_evidence(row, report):
    assert report["calls"] and all(c.get("http_status") == 200 and not c.get("failure") for c in report["calls"])
    assert report.get("schema") == "swarm/4" and report["run_id"] == row["id"]
    assert report["goal_id"] == row["goal"]["id"] and report["goal_revision"] == row["goal"]["revision"]
    assert report["state"] == row["state"] and report["revision"] == row["revision"]
    assert report["base"] == row["request"]["base"]
    assert report["delivery_hash"] and report["delivery_hash"] == row["goal"]["delivery_hash"]
    assert report["configured_checks_passed"] and row["goal"]["verified"]


def verify_demo_writes(workers):
    files = []
    for worker in workers:
        result = worker["result"]
        count = result.get("jcode_write_calls")
        assert type(count) is int and count == 1, "expected one confirmed write per worker"
        assert len(result.get("files") or []) == 1, "each write must produce one file"
        files.extend(result["files"])
    assert sorted(files) == ["intervals.py", "serialize.py"], "wrong write targets"


def check_failure(attempt):
    if attempt.get("failure_class") != "check_failed":
        return None
    output = attempt["result"].get("text", "").strip()
    if output == "verify: " + REPAIR_FEEDBACK:
        return "optional_separator"
    prefix = "verify: check failed: "
    label = output.removeprefix(prefix)
    if output.startswith(prefix) and label in {
        "imports", "empty_input", "single_list_to_tuple", "sort_disjoint_lists", "merge_mixed_pairs",
        "overlap_and_touch", "serialize_input_order", "serialize_normalized",
        "reject_reversed_tuple", "reject_empty_tuple", "reject_reversed_list", "reject_empty_list",
    }:
        return label
    return "unknown"


def verify_routes(attempts, calls, policy):
    for role, model in (("controller", "openai/gpt-6.3-astra"), ("worker", "deepseek/deepseek-flash")):
        assert policy[role]["group"] == f"group/swarm-{role}", f"{role}: group binding"
        assert policy[role]["expected_model"] == model, f"{role}: model binding"
    expected = {
        i: ("worker" if a["kind"] == "worker" else "controller", a["node"])
        for i, a in enumerate(attempts, 1) if a["kind"] != "integration"
    }
    assert {c["attempt_index"] for c in calls} == set(expected), "incomplete model attempt coverage"
    for c in calls:
        index = c["attempt_index"]
        role, node = expected[index]
        label = f"attempt {index} ({role})"
        assert (c["kind"], c["node"]) == (role, node), f"{label}: attribution"
        assert c["http_status"] == 200 and not c.get("failure"), f"{label}: request failed"
        assert c["policy_fingerprint"] == policy["policy_fingerprint"], f"{label}: policy"
        assert c["requested_model"] == policy[role]["group"], f"{label}: requested_model"
        assert c["sent_model"] == policy[role]["expected_model"], f"{label}: sent_model"
        assert c["served_model"] == c["sent_model"].split("/")[-1], f"{label}: unverified served_model"


def exercise(exe, destination, *, entry="cli", studio=None, multica=None, question=False):
    if question and entry != "studio":
        raise ValueError("question requires isolated Studio")
    repair = entry == "repair"
    destination.mkdir(mode=0o700, parents=True, exist_ok=False)
    with tempfile.TemporaryDirectory(prefix="swarm-studio-live-") as tmp:
        root = Path(tmp).resolve()
        with service(
            exe,
            root,
            entry if entry in ("studio", "multica", "orca") else None,
            repair=repair, question=question,
        ) as (ctl, run, env, policy):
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
                    MAGPIE_ADDR="127.0.0.1:3425",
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
