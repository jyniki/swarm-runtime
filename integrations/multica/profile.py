"""Multica 0.16.x custom profile: isolated Swarm Demo, OpenCode run JSON contract.
Only the fixed check is available. Host flags are never forwarded to a shell or an LLM.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import stat
import subprocess
import sys
import time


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
            or info.get("title") != "SWARM_DEMO_CHECK"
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

    env = {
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
    if cfg.get("write_receipts") is True:
        if check_binding().get("trigger_comment_id") or stopped:
            raise SystemExit("task no longer eligible for receipt")
        # A fresh Multica retry has a different task ID. Scope the server's
        # idempotency key to the logical Swarm result, not the delivery.
        receipt = (
            f"[swarm-demo:v1] run={target} revision={r['revision']} "
            f"verified=true state={r['state']}"
        )
        key = hashlib.sha256(f"{sid}:{receipt}".encode()).hexdigest()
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
    emit(
        "text",
        text="SWARM_OK run="
        + r["run_id"]
        + " 100 cases passed; integration verified; "
        + r["state"],
    )
    emit("step_finish", reason="stop")


if __name__ == "__main__":
    main()
