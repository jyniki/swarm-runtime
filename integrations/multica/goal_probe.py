"""Native Multica Goal acceptance. Run via lab.py <isolated-multica> --goal."""

import json
import pathlib
import subprocess
import time

from fixture import git_env
from test_model_chain import exercise


def exercise_multica(
    exe, sandbox, mc, multica, url, workspace, project, agent, live_output=None
):
    def submit(ctl, env, root):
        # No invocation of ctl can start a run here. The only writer is
        # the installed profile in Multica's own daemon and assigned task.
        title = (
            "Two independent parallel tasks: intervals.py normalize(pairs) sorts integer intervals, rejects start>=end with ValueError and merges touching/overlaps as tuples; serialize.py serialize(pairs) joins a:b pairs with commas. Only these files, no imports."
            if live_output
            else "区间规范化与序列化"
        )
        issue = mc(
            "issue",
            "create",
            "--title",
            title,
            "--project",
            project,
            "--status",
            "todo",
        )["id"]
        base = subprocess.check_output(
            ["git", "rev-parse", "HEAD"], cwd=root / "demo", env=git_env(), text=True
        ).strip()
        approval = {
            "title": title,
            "project": "demo",
            "base": base,
            "scope": ["intervals.py", "serialize.py"],
            "protected": ["verify.py"],
            "acceptance": "verify.py",
            "budget": {
                "max_requests": 16,
                "max_attempts": 5 if live_output else 8,
                "max_seconds": 120,
                "max_repairs": 1,
            },
        }
        config = {
            "workspace": workspace,
            "project": project,
            "agent": agent,
            "server": url,
            "multica": multica,
            "runtime_grant": str(pathlib.Path(env["SWARM_HOME"]) / "multica.json"),
            "goals": {issue: approval},
            "write_receipts": True,
        }
        (sandbox / "adapter.json").write_text(json.dumps(config))

        def wait(issue_id, count=1):
            deadline = time.monotonic() + 130
            while time.monotonic() < deadline:
                runs = mc("issue", "runs", issue_id)
                if len(runs) == count and all(
                    row["status"] in ("completed", "cancelled", "failed")
                    for row in runs
                ):
                    return runs
                time.sleep(0.5)
            raise AssertionError("Multica assignment timed out")

        # Matching title and assignee are insufficient without the issue grant.
        duplicate = mc(
            "issue",
            "create",
            "--allow-duplicate",
            "--title",
            title,
            "--project",
            project,
            "--status",
            "todo",
            "--assignee-id",
            agent,
        )
        unauthorized = wait(duplicate["id"])
        assert unauthorized[0]["status"] == "failed" and ctl("list") == []
        print("PASS: unapproved same-title issue refused before dispatch", flush=True)
        mc("issue", "assign", issue, "--to-id", agent)
        first = wait(issue)[0]
        assert first["status"] == "completed", (
            first["status"],
            first.get("error", "")[:140],
        )
        runs = ctl("list")
        assert len(runs) == 1
        rid = runs[0]["id"]
        run = ctl("inspect", rid)
        assert run["request"]["source"] == "multica"
        assert run["request"]["goal"] == title and run["request"]["base"] == base
        assert run["goal"]["verified"] and not run["goal"]["accepted"]
        receipt = (
            f"[swarm-goal:v2] run={rid} revision={run['revision']} "
            f"verified=true state=ready sha256={run['goal']['delivery_hash']} "
            f"worktree={pathlib.Path(run['delivery']).relative_to(root / 'trees')}"
        )
        assert receipt in str(first["result"])
        assert pathlib.Path(run["delivery"]).is_relative_to(root / "trees")
        attempts = [item["id"] for item in run["attempts"]]
        mc("issue", "rerun-task", first["id"], "--fresh")
        repeats = wait(issue, 2)
        assert all(
            row["status"] == "completed" and receipt in str(row["result"])
            for row in repeats
        )
        comments = [
            row
            for row in mc("issue", "comment", "list", issue, "--full")
            if row["content"].startswith("[swarm-goal:v2]")
        ]
        assert len(comments) == 1 and comments[0]["content"] == receipt
        assert (
            comments[0]["author_id"] == agent
            and comments[0]["source_task_id"] == first["id"]
        )
        assert [item["id"] for item in ctl("inspect", rid)["attempts"]] == attempts
        print(
            "PASS: native assignment + fresh rerun, one verified hash receipt, unchanged attempts",
            flush=True,
        )
        return rid

    if live_output:
        from live import exercise as run_live

        run_live(exe, live_output, entry="multica", multica=submit)
    else:
        exercise(exe, multica=submit)
