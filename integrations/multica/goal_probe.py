"""Native Multica Goal acceptance. Run via lab.py <isolated-multica> --goal."""

import json
import pathlib
import subprocess
import sys
import time

from fixture import git_env
from interval_demo import ACCEPTANCE, GOAL
from test_model_chain import exercise


def exercise_multica(
    exe, sandbox, mc, multica, url, workspace, project, agent, live_output=None, *, cancel_member=None,
    pin=None, provider_file=None
):
    def submit(ctl, env, root, *, plan_received=None):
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
            "acceptance": f"{GOAL} {ACCEPTANCE}" if live_output else "verify.py",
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
        if cancel_member:
            assert not live_output
            approval['member_cancel'] = True
            config['addr'] = env['SWARM_ADDR']
        (sandbox / "adapter.json").write_text(json.dumps(config))

        def wait(issue_id, count=1):
            deadline = time.monotonic() + 130
            while time.monotonic() < deadline:
                runs = mc("issue", "runs", issue_id)
                if len(runs) > count:
                    raise AssertionError(('unexpected Multica assignments', [r['status'] for r in runs]))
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
        if cancel_member:
            # A plan attempt is recorded before the controller reaches the upstream.
            # Wait for actual receipt, not a timing guess under concurrent builds.
            if plan_received is None or not plan_received.wait(timeout=25):
                raise AssertionError('controller did not reach the synthetic upstream before cancellation')
            return cancel_active(ctl, mc, sandbox, root, env['SWARM_ADDR'], workspace, url, issue, cancel_member)
        first = wait(issue)[0]
        runs = ctl("list")
        assert len(runs) == 1
        rid = runs[0]["id"]
        run = ctl("inspect", rid)
        assert run["request"]["source"] == "multica"
        assert run["request"]["goal"] == title and run["request"]["base"] == base
        if not live_output and run['state'] == 'blocked':
            code = run['model_failure']
            assert first['status'] == 'failed' and 'SWARM_BLOCKED model_failure=' + code in (first.get('error') or '')
            assert not run['goal']['verified'] and not run['goal']['delivery_hash']
            assert not any(row['content'].startswith('[swarm-goal:v2]') for row in mc('issue', 'comment', 'list', issue, '--full'))
            return rid
        assert first["status"] == "completed", first["status"]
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

        run_live(exe, live_output, entry="multica", multica=submit, pin=pin, provider_file=provider_file)
    else:
        exercise(exe, multica=submit, cancel_probe=bool(cancel_member))


def cancel_active(ctl, mc, sandbox, root, address, workspace, url, issue, member):
    deadline = time.monotonic() + 25
    while time.monotonic() < deadline:
        rows = ctl('list')
        if len(rows)==1:
            run = ctl('inspect', rows[0]['id'])
            if run['state']=='running' and run.get('attempts') and run['attempts'][0]['kind']=='plan':
                break
        time.sleep(.1)
    else:
        raise AssertionError('no active Goal')
    task, = mc('issue','runs',issue)
    assert task['status']=='running'
    rid = run['id']
    proof = sandbox / ('cancel-'+task['id'])

    def apply(target=rid, token=member, reject=None):
        result = subprocess.run([sys.executable,'-B',pathlib.Path(__file__).with_name('cancel_goal.py'),
                    '--root',sandbox,'--runtime',root,'--address',address,'--issue',issue,
                    '--task',task['id'],'--run',target], input=token+'\n', text=True,
                    capture_output=True,timeout=5,env={'MULTICA_SERVER_URL':url,'MULTICA_WORKSPACE_ID':workspace})
        if reject:
            assert result.returncode and reject in result.stderr, result.stderr[:120]
        else:
            assert result.returncode==0, result.stderr[:120]

    apply(token='mat_fixture', reject='member authentication required')
    apply(reject='no explicit member cancellation')
    assert not proof.exists() and ctl('inspect',rid)['state']=='running'
    mc('issue','cancel-task',task['id'])
    apply(target='0'*24,reject='local API refused')
    assert not proof.exists()
    apply()
    apply(reject='receipt already claimed')
    for _ in range(80):
        final=ctl('inspect',rid)
        if final['state']=='cancelled':
            break
        time.sleep(.1)
    assert final['state']=='cancelled' and proof.is_dir()
    assert len(final['attempts'])==1 and len(ctl('list'))==1 and not final['goal']['verified']
    assert not any(c['content'].startswith('[swarm-goal:v2]') for c in mc('issue','comment','list',issue,'--full'))
    return rid
