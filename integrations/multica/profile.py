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
    match = re.search(r"^Your assigned issue ID is: ([a-f0-9-]{36})$", text, re.M)
    if len(text) > 2**20 or not match:
        raise SystemExit("missing issue binding")
    issue = match.group(1)
    if os.environ.get("MULTICA_SERVER_URL", "").rstrip("/") != cfg["server"]:
        raise SystemExit("server mismatch")
    info = json.loads(
        subprocess.check_output(
            [cfg["multica"], "issue", "get", issue, "--output", "json"],
            timeout=7,
            text=True,
        )
    )
    info = info.get("issue", info)
    if (
        info.get("id") != issue
        or info.get("title") != "SWARM_DEMO_CHECK"
        or info.get("workspace_id") != workspace
        or info.get("project_id") != cfg["project"]
    ):
        raise SystemExit("wrong demo issue")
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

    stopped=False
    def interrupt(*_):
        nonlocal stopped
        stopped=True
    signal.signal(signal.SIGTERM,interrupt)
    signal.signal(signal.SIGINT,interrupt)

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

    emit("step_start")
    if stopped: raise SystemExit('cancelled before submission')
    r = view("start")
    target=r["run_id"]
    for _ in range(120):
        if stopped:
            if r['state'] in ('running','queued'):
                view('cancel',target)
            raise SystemExit('interrupted')
        if r["verified"] or r["state"] in ("blocked", "cancelled", "paused"):
            break
        time.sleep(0.15)
        r = view("status")
    if not r["verified"]:
        raise SystemExit("Swarm check incomplete")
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
