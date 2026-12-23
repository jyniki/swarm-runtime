#!/usr/bin/env python3
"""Confirm an already cancelled local Multica Demo task. Never dispatch or cancel work."""

import argparse
from datetime import datetime
import hashlib
from http.client import HTTPConnection, HTTPException
import json
import os
from pathlib import Path
import re
import stat
import sys
import time

UUID = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}")


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def private_dir(path):
    info = path.lstat()
    require(stat.S_ISDIR(info.st_mode) and info.st_uid == os.getuid()
            and stat.S_IMODE(info.st_mode) == 0o700, "not a private demo directory")


def private_read(path):
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as f:
        info = os.fstat(f.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_uid == os.getuid()
                and stat.S_IMODE(info.st_mode) == 0o600 and info.st_size <= 65536,
                "invalid private demo file")
        return f.read(65537)


def local_port(addr):
    match = re.fullmatch(r"127\.0\.0\.1:([1-9][0-9]{0,4})", addr)
    require(match and int(match[1]) <= 65535, "expected a loopback endpoint")
    return int(match[1])


def request(port, token, path, *, workspace=None, payload=None, key=None):
    # No ambient proxy, redirect following, cookies or CLI config fallback.
    headers = {"Authorization": "Bearer " + token, "Content-Type": "application/json"}
    if path.startswith("/v1/") and not workspace:
        headers.update({"X-Swarm-Protocol": "swarm/4", "X-Swarm-Instance": hashlib.sha256(token.encode()).hexdigest()[:24]})
    if key:
        headers["Idempotency-Key"] = key
    if workspace:
        headers["X-Workspace-ID"] = workspace
    client = HTTPConnection("127.0.0.1", port, timeout=1)
    try:
        body = json.dumps(payload) if payload is not None else None
        client.request("POST" if body else "GET", path, body, headers)
        response = client.getresponse()
        require(response.status == 200, "local API refused confirmation")
        raw = response.read((1 << 20) + 1)
        require(len(raw) <= 1 << 20, "oversized API response")
        return json.loads(raw)
    finally:
        client.close()


def verify_member(cfg, issue, task, title, *, first_only=False):
    workspace, agent = cfg["workspace"], cfg["agent"]
    require(cfg["server"].startswith("http://") and os.getenv("MULTICA_SERVER_URL") == cfg["server"]
            and os.getenv("MULTICA_WORKSPACE_ID") == workspace, "unexpected Multica instance")
    mc_port, sw_port = local_port(cfg["server"][7:]), local_port(cfg["addr"])
    require(mc_port != sw_port and not os.getenv("MULTICA_TASK_ID") and not os.getenv("MULTICA_AGENT_ID"),
            "independent member client required")
    require(not sys.stdin.isatty(), "pipe a dedicated member token on stdin")
    member = sys.stdin.readline(8193).strip()
    require(member and len(member) <= 8192 and not member.startswith(("mat_", "mdt_")),
            "member authentication required")
    def mc(path):
        return request(mc_port, member, "/api/" + path, workspace=workspace)

    me = mc("me")["id"]
    require(UUID.fullmatch(me), "unverified member identity")
    info = mc("issues/" + issue)
    require(info["id"] == issue and info["workspace_id"] == workspace and info["project_id"] == cfg["project"]
            and info["title"] == title and info["assignee_type"] == "agent"
            and info["assignee_id"] == agent, "issue is not assigned to this demo")
    history = mc(f"issues/{issue}/task-runs")
    require(not first_only or len(history) == 1, "ambiguous goal task history")
    rows = [x for x in history if x["id"] == task]
    require(len(rows) == 1, "task not found on issue")
    row = rows[0]
    require(row["workspace_id"] == workspace and row["agent_id"] == agent and row["issue_id"] == issue
            and row["started_at"]
            and row["status"] == "cancelled" and row["cancelled_by"]["type"] == "member"
            and row["cancelled_by"]["id"] == me and not any(row.get(k) for k in (
                "reassigned_to_task_id", "reassigned_to_agent_id", "trigger_comment_id",
                "cancelled_by_comment_change", "failure_reason", "error")),
            "no explicit member cancellation for this task")
    completed = datetime.fromisoformat(row["completed_at"].replace("Z", "+00:00"))
    require(completed.tzinfo and 0 <= time.time() - completed.timestamp() < 5,
            "stale or invalid member cancellation")
    return sw_port, completed


def main():
    parser = argparse.ArgumentParser(description=__doc__, epilog=(
        "Read a dedicated Demo member token from stdin. MULTICA_SERVER_URL and "
        "MULTICA_WORKSPACE_ID must match the private adapter.json. Use immediately "
        "after issue cancel-task; this command neither requests nor retries cancellation."
    ))
    parser.add_argument("--root", type=Path, required=True, help="private absolute Demo root containing adapter.json")
    parser.add_argument("--issue", required=True, help="Multica Issue UUID")
    parser.add_argument("--task", required=True, help="cancelled Multica task UUID")
    parser.add_argument("--run", required=True, help="original Multica-created Swarm Run ID")
    args = parser.parse_args()
    root, issue, task, run = args.root, args.issue, args.task, args.run
    require(root.is_absolute() and UUID.fullmatch(issue) and UUID.fullmatch(task)
            and re.fullmatch(r"[0-9a-f]{24}", run), "invalid identifiers or demo root")
    private_dir(root)
    state = root / "state"
    private_dir(state)
    private_dir(root / "demo")
    cfg = json.loads(private_read(root / "adapter.json"))
    settings = json.loads(private_read(state / "config.json"))
    workspace, agent = cfg["workspace"], cfg["agent"]
    require(cfg.get("cancel_receipts") is True and cfg["home"] == str(state)
            and settings.get("demo_sessions") is True and not settings["roots"] and not settings["nodes"]
            and settings["projects"] == {"demo": str(root / "demo")}
            and settings["worktrees"] == str(root / "trees")
            and all(UUID.fullmatch(s) for s in (workspace, agent, cfg["project"])),
            "not an isolated demo instance")
    sw_port, completed = verify_member(cfg, issue, task, "SWARM_DEMO_CHECK")
    swarm = private_read(state / "api.token").decode().strip()
    require(re.fullmatch(r"[0-9a-f]{48}", swarm), "invalid demo token")

    # Keep the marker after consumption, even when the Run has since stopped.
    proof = root / f"cancel-{task}"
    require(not proof.exists(), "receipt already issued")

    sid = "ses_" + hashlib.sha256(f"{workspace}:{agent}:{issue}".encode()).hexdigest()[:32]
    conversation = agent + ":" + sid
    detail = request(sw_port, swarm, "/v1/runs/" + run)
    origin = detail["request"]
    require(detail["id"] == run and detail["path"] == str((root / "demo").resolve())
            and origin["source"] == "multica" and origin["project"] == "demo",
            "run did not originate from this Multica issue")
    session = request(sw_port, swarm, "/v1/demo/session", payload=dict(
        source="multica", environment=workspace, conversation=conversation, op="status",
    ))
    require(session["run_id"] == run and session.get("origin_session") is True,
            "run did not originate from this Multica issue")
    require(session["state"] in ("running", "queued"),
            "run is not active on this issue")
    now = time.time()
    require(0 <= now - completed.timestamp() < 5, "cancellation expired during verification")
    os.umask(0o077)
    proof.mkdir(mode=0o700)  # Exclusive claim, including concurrent attempts.
    pending = proof / "pending"
    with pending.open("x") as dst:
        json.dump(dict(workspace=workspace, agent=agent, issue=issue, task=task, run=run,
                       status="cancelled", actor="member", issued=now), dst)
    pending.rename(proof / "receipt.json")
    print("issued one-time demo receipt; check Swarm for final status")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, TypeError, KeyError, AttributeError, HTTPException):
        raise SystemExit("unverified local cancellation; no authorization") from None
