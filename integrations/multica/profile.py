"""Multica 0.16.x custom profile: isolated Swarm Demo, OpenCode run JSON contract.
Only locally approved issue goals or the isolated fixed check are available.
Host flags, comments and prompt text never become commands or model input.
"""

import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import signal
import stat
import subprocess
import sys
import time


def blocked_event(sid, run):
    code = run.get('model_failure')
    if code not in ('responses_required', 'gateway_rejected',
                    'gateway_unavailable', 'quota_exhausted', 'rate_limited', 'limit_unspecified',
                    'response_truncated', 'response_invalid', 'response_incomplete', 'response_failed', 'response_empty'):
        code = 'unresolved'
    return dict(type='error', sessionID=sid, timestamp=int(time.time() * 1000),
                error=dict(name='SwarmBlocked', data=dict(message='SWARM_BLOCKED model_failure=' + code)))


def configured_policy(policy):
    if not isinstance(policy, dict):
        return False
    fields = dict(policy)
    for role, agent in [('controller', 'codex'), ('worker', 'jcode')]:
        binding = fields.pop(role, None)
        if not isinstance(binding, dict):
            return False
        model = binding.get('model')
        if (not isinstance(model, str) or len(model) > 128
                or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._:-]*(/[A-Za-z0-9][A-Za-z0-9._:-]*)+', model)):
            return False
        provider, _, identifier = model.partition('/')
        protocol = binding.get('protocol')
        allowed = ('responses',) if role == 'controller' else ('responses', 'chat/completions', 'messages')
        if (provider.lower() in ('group', 'unknown') or identifier == 'unknown'
                or protocol not in allowed or protocol == 'messages' and provider != 'deepseek'
                or binding != dict(agent=agent, provider=provider, model=model, protocol=protocol)):
            return False
    return fields == dict(policy_version='native/7', classifier='swarm/task-v2', effort='auto')


def unique_fields(pairs):
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError('duplicate health field')
    return fields


def valid_health(health, instance):
    if not isinstance(health, dict) or health.keys() != {
            'protocol', 'version', 'instance', 'client', 'demo', 'capabilities', 'adapters', 'routing_policy', 'coordinator'}:
        return False
    boot = health['coordinator']
    caps = health['capabilities']
    return (health['protocol'] == 'swarm/6' and health['version'] == '4.0.0-alpha.7'
            and health['client'] == 'multica' and health['demo'] is False
            and isinstance(instance, str) and re.fullmatch('[0-9a-f]{24}', instance) is not None
            and health['instance'] == instance
            and isinstance(boot, dict) and boot.keys() == {'owner', 'generation', 'boot_id'}
            and type(boot['generation']) is int and 1 <= boot['generation'] < 2**64
            and isinstance(boot['owner'], str) and re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,95}', boot['owner']) is not None
            and isinstance(boot['boot_id'], str) and re.fullmatch('[0-9a-f]{24}', boot['boot_id']) is not None
            and isinstance(caps, list) and all(isinstance(cap, str) for cap in caps)
            and len(caps) == len(set(caps)) and 'admin' not in caps
            and {'projects', 'runs', 'delivery', 'submit'} <= set(caps)
            and health['adapters'] == dict(commander='codex', worker='jcode', provider='native')
            and configured_policy(health['routing_policy']))


def scoped_goal(cfg, approval, sid, check_binding, stopped):
    """Use the project-scoped protocol; never read api.token or execute host text."""
    grant = Path(cfg["runtime_grant"])
    info = grant.lstat()
    if (not grant.is_absolute() or not stat.S_ISREG(info.st_mode)
            or info.st_uid != os.getuid() or info.st_mode & 0o077):
        raise SystemExit("private project grant required")
    desc = json.loads(grant.read_text())
    if desc.get("client") != "multica" or desc["protocol"] != "swarm/6" or not re.fullmatch(r"127[.]0[.]0[.]1:[0-9]+", desc["address"]):
        raise SystemExit("invalid runtime grant")
    headers = {"X-Swarm-Protocol": desc["protocol"], "X-Swarm-Instance": desc["instance"],
               "Authorization": "Bearer " + desc["token"]}
    key = "multica-" + sid

    def call(path, body=None):
        # HTTPConnection has no redirects or environment proxy fallback.
        conn = http.client.HTTPConnection(desc["address"], timeout=12)
        try:
            if body is None:
                conn.request("GET", "/v1/" + path, headers=headers)
            else:
                conn.request("POST", "/v1/" + path, json.dumps(body).encode(),
                             {**headers, "Idempotency-Key": key, "Content-Type": "application/json"})
            reply = conn.getresponse()
            if reply.status != 200:
                raise SystemExit(f"scoped runtime refused request: {reply.status}")
            data = reply.read((4 << 20) + 1)
            if len(data) > 4 << 20:
                raise SystemExit('oversized runtime response')
            try:
                return json.loads(data.decode('utf-8'), object_pairs_hook=unique_fields if path == 'health' else None)
            except (ValueError, RecursionError):
                raise SystemExit('invalid runtime response') from None
        finally:
            conn.close()

    if not valid_health(call("health"), desc["instance"]):
        raise SystemExit("unexpected runtime instance or capabilities")
    project = {"id": approval["project"], "base": approval["base"]}
    if dict(project, control=True) not in call("projects") or not approval.get("scope"):
        raise SystemExit("unapproved project, scope or baseline")
    body = dict(project=project["id"], base=project["base"], goal=approval["title"],
                acceptance=approval["acceptance"],
                policy=dict(autonomy="L3", quality="strict", scope=approval["scope"],
                            protected=approval.get("protected", []), budget=approval["budget"]))
    if check_binding().get("trigger_comment_id") or stopped():
        raise SystemExit("issue no longer eligible")
    try:
        run = call("runs", body)
    except (OSError, http.client.HTTPException):
        # An ambiguous submit is never resent here. Recover only by the same key.
        run = call("receipts/" + key)
    target = run["id"]
    if not re.fullmatch(r"[a-f0-9]{24}", target):
        raise SystemExit("invalid scoped run identity")
    deadline = time.monotonic() + 120
    while True:
        req = run["request"]
        if (stopped() or req.get("source") != "multica" or run["id"] != target or req["project"] != project["id"]
                or req["base"] != project["base"] or req["goal"] != body["goal"]
                or req["commander"] != "codex" or req["acceptance"] != body["acceptance"]):
            raise SystemExit("detached or binding changed")
        if run["state"] == "ready":
            break
        if run["state"] == "blocked" and run.get("blocking_attempt") and run.get("model_failure"):
            return dict(state="blocked", model_failure=run["model_failure"])
        if run["state"] not in ("running", "queued", "revising") or time.monotonic() >= deadline:
            raise SystemExit("goal incomplete; detached from runtime")
        time.sleep(.35)
        run = call("runs/" + target)
    goal = run["goal"]
    delivery = call(f"runs/{target}/delivery?revision={run['revision']}")
    if (goal["verified"] is not True or not goal["evidence"]
            or delivery["hash"] != goal["delivery_hash"]
            or not re.fullmatch(r"[0-9a-f]{64}", delivery["hash"])
            or delivery["revision"] != run["revision"] or not delivery["worktree"]):
        raise SystemExit("goal delivery not verified")
    # Expose only the delivery identifier relative to the configured worktree
    # root. Never publish a local home directory or a source checkout path.
    tree = Path(delivery["worktree"])
    location = f"{tree.parent.name}/{tree.name}"
    if (not tree.is_absolute() or tree.name != project["id"]
            or not re.fullmatch(r"swarm-[0-9a-f]{24}/[A-Za-z0-9][A-Za-z0-9_.-]{0,95}", location)):
        raise SystemExit("unverified worktree location")
    return dict(run_id=target, state="ready", revision=run["revision"],
                verified=True, delivery_hash=delivery["hash"], location=location)


def previous_receipt(cfg, issue, receipt):
    # The CLI's --full disables folding but drops X-Comments-Truncated, even
    # when a whole thread was omitted. Never infer completeness from length.
    match = re.fullmatch(r"http://127[.]0[.]0[.]1:([0-9]+)", cfg["server"])
    if not match or not 0 < int(match[1]) <= 65535:
        raise SystemExit("expected local Multica instance")
    conn = http.client.HTTPConnection("127.0.0.1", int(match[1]), timeout=7)
    try:
        conn.request("GET", f"/api/issues/{issue}/comments", headers={
            "Authorization": "Bearer " + os.environ["MULTICA_TOKEN"],
            "X-Workspace-ID": cfg["workspace"],
        })
        reply = conn.getresponse()
        if reply.status != 200 or any(reply.getheader(h) is not None for h in (
            "X-Comments-Truncated", "X-Multica-Next-Before", "X-Multica-Next-Before-Id"
        )):
            raise SystemExit("incomplete Multica comment history")
        limit = 4 << 20
        raw = reply.read(limit + 1)
        if len(raw) > limit or (reply.length is not None and reply.length != 0):
            raise SystemExit("incomplete Multica comment history")
        rows = json.loads(raw)
    except (OSError, ValueError, http.client.HTTPException):
        raise SystemExit("unavailable Multica comment history") from None
    finally:
        conn.close()
    if not isinstance(rows, list):
        raise SystemExit("invalid Multica comment history")
    prior = None
    for row in rows:
        if (not isinstance(row, dict) or row.get("issue_id") != issue
                or not isinstance(row.get("content"), str) or not row.get("author_type")
                or not row.get("author_id") or row.get("content_truncated") or row.get("folded_count")):
            raise SystemExit("invalid Multica comment history")
        if row["author_type"] != "agent" or row["author_id"] != cfg["agent"]:
            continue
        if row.get("deleted_at"):
            raise SystemExit("deleted Multica agent comment; receipt uncertain")
        if row["content"] == receipt:
            if prior is not None or not row.get("source_task_id"):
                raise SystemExit("ambiguous Multica receipt")
            prior = row
    return prior


def main():
    if sys.argv[1:] in (["version"], ["--version"], ["-v"]):
        print("Swarm Demo 1.1.0-rc.1")
        return
    if sys.argv[1:2] == ["models"]:
        print("swarm/demo")
        return
    p = argparse.ArgumentParser()
    p.add_argument("op", choices=["run"])
    p.add_argument("--format", choices=["json"], required=True)
    p.add_argument("--dir")
    p.add_argument("--model")
    p.add_argument("--session")
    p.add_argument("--variant")
    # Multica appends this flag on this transport. It grants no permissions here.
    p.add_argument("--dangerously-skip-permissions", action="store_true")
    args = p.parse_args()
    config = Path(__file__).resolve().parent.parent / "adapter.json"
    cfg = json.loads(config.read_text())
    workspace = os.environ.get("MULTICA_WORKSPACE_ID")
    task = os.environ.get("MULTICA_TASK_ID")
    agent = os.environ.get("MULTICA_AGENT_ID")
    if not workspace or workspace != cfg["workspace"] or not task or not agent:
        raise SystemExit("not an authorized Multica Demo task")
    if agent != cfg.get("agent") or not re.fullmatch(
        "http://127[.]0[.]0[.]1:[0-9]+", cfg["server"]
    ):
        raise SystemExit("wrong agent or nonlocal instance")
    text = sys.stdin.read(2**20 + 1)
    matches = re.findall(
        r"^Your assigned issue ID is: ([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})$",
        text, re.M,
    )
    if len(text) > 2**20 or len(matches) != 1:
        raise SystemExit("missing issue binding")
    issue = matches[0]
    approval = None
    if "runtime_grant" in cfg or "goals" in cfg:
        approval = cfg.get("goals", {}).get(issue)
        if not approval or not cfg.get("runtime_grant"):
            raise SystemExit("issue has no local goal authorization")
    if os.environ.get("MULTICA_SERVER_URL", "").rstrip("/") != cfg["server"]:
        raise SystemExit("server mismatch")
    if not os.environ.get("MULTICA_TOKEN", "").startswith("mat_"):
        raise SystemExit("missing Multica task token")

    def mc(*cmd):
        return json.loads(
            subprocess.check_output(
                [cfg["multica"], "issue", *cmd, "--output", "json"],
                timeout=7,
                text=True,
            )
        )

    def check_binding():
        info = mc("get", issue)
        info = info.get("issue", info)
        if (
            info.get("id") != issue
            or info.get("title") != (approval["title"] if approval else "SWARM_DEMO_CHECK")
            or info.get("workspace_id") != workspace
            or info.get("project_id") != cfg["project"]
            or info.get("assignee_type") != "agent"
            or info.get("assignee_id") != agent
        ):
            raise SystemExit("wrong demo issue")
        # The prompt is untrusted: verify this daemon task belongs to the issue.
        active = mc("runs", issue, "--active")
        for item in active:
            if (
                item.get("id") == task
                and item.get("agent_id") == agent
                and item.get("workspace_id") == workspace
                and item.get("issue_id") == issue
                and item.get("status") == "running"
            ):
                return item
        raise SystemExit("not an active assigned task")

    dispatch = check_binding()
    sid = (
        "ses_"
        + hashlib.sha256((workspace + ":" + agent + ":" + issue).encode()).hexdigest()[
            :32
        ]
    )
    if args.session and args.session != sid:
        raise SystemExit("session mismatch")

    def emit(kind, **kw):
        print(
            json.dumps(
                dict(
                    type=kind,
                    sessionID=sid,
                    timestamp=int(time.time() * 1000),
                    part=dict(type=kind.replace("_", "-"), **kw),
                )
            ),
            flush=True,
        )

    env = {} if approval else {
        "PATH": "/usr/bin:/bin",
        "HOME": cfg["home"],
        "SWARM_HOME": cfg["home"],
        "SWARM_ADDR": cfg["addr"],
    }

    stopped = False

    def interrupt(*_):
        nonlocal stopped
        stopped = True

    signal.signal(signal.SIGTERM, interrupt)
    signal.signal(signal.SIGINT, interrupt)

    def view(op, *args):
        return json.loads(
            subprocess.check_output(
                [
                    cfg["ctl"],
                    "demo-session",
                    "multica",
                    workspace,
                    agent + ":" + sid,
                    op,
                    *args,
                ],
                env=env,
                cwd=cfg["home"],
                text=True,
                timeout=8,
            )
        )

    def confirmed_cancel(target):
        # SIGTERM also means daemon shutdown. Multica revokes the task token
        # immediately on cancellation, so require an independent owner receipt
        # from the private Demo directory. Never fall back to owner credentials.
        if cfg.get("cancel_receipts") is not True or not re.fullmatch(r"[a-f0-9-]{36}", task):
            return False
        proof = config.parent / f"cancel-{task}" / "receipt.json"
        expected = dict(
            workspace=workspace, agent=agent, issue=issue, task=task, run=target,
            status="cancelled", actor="member",
        )
        # The OpenCode transport allows 5s between SIGTERM and SIGKILL.
        deadline = time.monotonic() + 2
        while time.monotonic() < deadline:
            try:
                for directory in (config.parent, proof.parent):
                    parent = directory.lstat()
                    if (not stat.S_ISDIR(parent.st_mode) or parent.st_uid != os.getuid()
                            or stat.S_IMODE(parent.st_mode) != 0o700):
                        return False
                fd = os.open(proof, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
            except FileNotFoundError:
                time.sleep(.05)
                continue
            except OSError:
                return False
            try:
                with os.fdopen(fd, "rb") as src:
                    info = os.fstat(fd)
                    if (
                        not stat.S_ISREG(info.st_mode)
                        or info.st_uid != os.getuid()
                        or stat.S_IMODE(info.st_mode) != 0o600
                        or info.st_size > 1024
                    ):
                        return False
                    receipt = json.loads(src.read(1025))
                    if not isinstance(receipt, dict):
                        return False
                    issued = receipt.pop("issued", None)
                    if (receipt != expected or type(issued) not in (int, float)
                            or not 0 <= time.time() - issued < 2):
                        return False
                    proof.unlink()
                    return True
            except (ValueError, OSError):
                return False
        return False

    emit("step_start")
    if dispatch.get("trigger_comment_id"):
        # Neither a receipt nor an arbitrary comment is a dispatch command.
        emit("text", text="SWARM_IGNORED comment-triggered task")
        emit("step_finish", reason="stop")
        return
    if stopped:
        raise SystemExit("cancelled before submission")
    if approval:
        r = scoped_goal(cfg, approval, sid, check_binding, lambda: stopped)
        if r["state"] == "blocked":
            if check_binding().get("trigger_comment_id") or stopped:
                raise SystemExit("task no longer eligible for diagnosis")
            print(json.dumps(blocked_event(sid, r)), flush=True)
            raise SystemExit(1)
        target = r["run_id"]
        receipt = (f"[swarm-goal:v2] run={target} revision={r['revision']} "
                   f"verified=true state=ready sha256={r['delivery_hash']} worktree={r['location']}")
        message = "SWARM_OK " + receipt
    else:
        r = view("start")
        target = r["run_id"]
        for _ in range(120):
            if r["run_id"] != target:
                raise SystemExit("Swarm binding changed")
            if stopped:
                break
            if r["verified"] or r["state"] in ("blocked", "cancelled", "paused"):
                break
            time.sleep(0.15)
            if stopped:
                break
            try:
                r = view("status")
            except subprocess.CalledProcessError:
                # The daemon signals the process group, including an active poll.
                if not stopped:
                    raise
                break
        if stopped and r["run_id"] == target and r["state"] in ("running", "queued"):
            if confirmed_cancel(target):
                view("cancel", target)
                raise SystemExit("confirmed Multica cancellation")
            raise SystemExit("interrupted; detached without cancelling Swarm")
        if not r["verified"] or stopped or r["run_id"] != target:
            raise SystemExit("Swarm check incomplete")
        receipt = (f"[swarm-demo:v1] run={target} revision={r['revision']} "
                   f"verified=true state={r['state']}")
        message = f"SWARM_OK run={target} 100 cases passed; integration verified; {r['state']}"
    if cfg.get("write_receipts") is True:
        if check_binding().get("trigger_comment_id") or stopped:
            raise SystemExit("task no longer eligible for receipt")
        # A fresh Multica retry has a different task ID. Scope the server's
        # idempotency key to the logical Swarm result, not the delivery.
        key = hashlib.sha256(f"{sid}:{receipt}".encode()).hexdigest()
        saved = previous_receipt(cfg, issue, receipt)
        if saved is None:
            if check_binding().get("trigger_comment_id") or stopped:
                raise SystemExit("task no longer eligible for receipt")
            saved = mc(
                "comment", "add", issue, "--idempotency-key", key, "--content", receipt
            )
        if (
            saved.get("issue_id") != issue
            or saved.get("author_type") != "agent"
            or saved.get("author_id") != agent
            or not saved.get("source_task_id")
            or saved.get("content") != receipt
        ):
            raise SystemExit("invalid receipt from Multica")
    emit("text", text=message)
    emit("step_finish", reason="stop")


if __name__ == "__main__":
    main()
