"""Use a disposable loopback-only T3 service and the real ACP approval protocol."""

import json
import os
import re
import shutil
import signal
import subprocess
import sys
import time
import uuid
from contextlib import closing, contextmanager
from pathlib import Path

from fixture import settled_block
from route_fixture import port


@contextmanager
def host(t3, base, env, repo, tcp):
    child = subprocess.Popen(
        [
            t3,
            "--base-dir",
            base,
            "--host",
            "127.0.0.1",
            "--port",
            str(tcp),
            "--no-browser",
        ],
        env=env,
        cwd=repo,
        start_new_session=True,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    try:
        yield child
    finally:
        if child.poll() is None:
            os.killpg(child.pid, signal.SIGTERM)
            try:
                child.wait(timeout=7)
            except subprocess.TimeoutExpired:
                os.killpg(child.pid, signal.SIGKILL)
                child.wait(timeout=5)


def submit_t3(exe, ctl, env, root, *, goal="区间规范化与序列化", allow_blocked=False):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "examples/swarm-demo"))
    from t3_controls import connect, until

    base = root / "t3"
    state = root / "state"
    repo = root / "demo"
    cfg = json.loads((state / "config.json").read_text())
    if not (
        str(root) == env["HOME"]
        and str(state) == env["SWARM_HOME"]
        and cfg["projects"] == {"demo": str(repo)}
        and not cfg.get("nodes")
        and not cfg.get("demo_sessions")
        and not cfg.get("studio_demo")
        and env["SWARM_ADDR"].startswith("127.0.0.1:")
        and cfg["provider_profile"] == "native"
                and set(cfg["providers"]).issuperset({"controller", "worker", "controller_model", "worker_model",
                                      "controller_protocol", "worker_protocol"})
    ):
        raise RuntimeError("Expected isolated demo only")
    t3 = shutil.which("t3", path=env["PATH"])
    if not t3:
        raise RuntimeError("T3 CLI required")
    folder = base / "userdata"
    folder.mkdir(parents=True)
    host_env = dict(env, T3CODE_HOME=str(base))
    provider = "swarm-isolated"
    args = [
        f"SWARM_HOME={state}",
        f"SWARM_ADDR={env['SWARM_ADDR']}",
        str(exe),
        "acp",
        "--project",
        "demo",
        "--allow-runs",
        "--environment",
        "t3fixture",
        "--wait",
        "90s",
    ]
    (folder / "settings.json").write_text(
        json.dumps(
            {
                "providerInstances": {
                    provider: {
                        "driver": "acpRegistry",
                        "displayName": "Swarm isolated",
                        "enabled": True,
                        "config": {
                            "source": "local",
                            "enabled": True,
                            "commandPath": "/usr/bin/env",
                            "commandArgs": args,
                            "customModels": ["swarm"],
                        },
                    }
                }
            }
        )
    )

    def command(*argv, output=True):
        result = subprocess.run(
            [t3, *argv, "--base-dir", base],
            check=False,
            env=host_env,
            cwd=repo,
            capture_output=True,
            text=True,
            timeout=30,
        )
        if result.returncode:
            raise RuntimeError(f"T3 {argv[0]} {argv[1]} failed")
        return json.loads(result.stdout) if output else result.stdout

    def cli(*argv):
        return command(*argv, "--json")

    project = command(
        "project", "add", repo, "--title", "Synthetic delivery", output=False
    )
    project_id = re.search(r"Added project ([a-f0-9-]{36}) ", project)[1]
    tcp = port()
    tid = str(uuid.uuid4())
    with host(t3, base, host_env, repo, tcp) as proc:
        for _ in range(30):
            if proc.poll() is not None:
                raise RuntimeError("T3 quit during startup")
            try:
                cli("thread", "list", "--project", repo)
                break
            except RuntimeError:
                time.sleep(0.25)
        else:
            raise RuntimeError("T3 CLI did not become ready")
        pair = cli(
            "auth",
            "pairing",
            "create",
            "--scope",
            "orchestration:read",
            "--scope",
            "orchestration:operate",
            "--ttl",
            "1m",
        )
        with closing(connect(tcp, pair["credential"])) as ws:
            seq = 0

            def rpc(name, **params):
                nonlocal seq
                seq += 1
                ws.send(
                    json.dumps(
                        {
                            "_tag": "Request",
                            "id": str(seq),
                            "tag": "orchestration." + name,
                            "payload": params,
                            "headers": [],
                        }
                    )
                )
                for _ in range(20):
                    response = json.loads(ws.recv())
                    if response.get("_tag") == "Ping":
                        ws.send(json.dumps({"_tag": "Pong"}))
                        continue
                    if response.get("_tag") == "Pong":
                        continue
                    break
                if (
                    response.get("requestId") != str(seq)
                    or response["exit"]["_tag"] != "Success"
                ):
                    raise RuntimeError(
                        f"T3 RPC failed: {name} ({response.get('_tag')}, seq={seq}, id={response.get('requestId')})"
                    )
                return response["exit"]["value"]

            def dispatch(op, **params):
                rpc(
                    "dispatchCommand",
                    type=op,
                    threadId=tid,
                    commandId=str(uuid.uuid4()),
                    **params,
                )

            def thread():
                return cli("thread", "show", tid)["thread"]

            dispatch(
                "thread.create",
                projectId=project_id,
                title="Synthetic delivery",
                createdBy="user",
                creationSource="web",
                runtimeMode="approval-required",
                interactionMode="default",
                branch=None,
                worktreePath=None,
                modelSelection={"instanceId": provider, "model": "swarm"},
            )
            target = thread()
            assert (
                target["runtimeMode"] == "approval-required"
                and target["providerInstanceId"] == provider
            )
            dispatch(
                "message.dispatch",
                text="/new " + goal,
                attachments=[],
                messageId=str(uuid.uuid4()),
                createdBy="user",
                creationSource="web",
                dispatchMode={"type": "start_immediately"},
            )
            until(thread, lambda v: v["pendingRequestCount"] == 1)
            (request,) = rpc("getThreadProjection", threadId=tid)["runtimeRequests"]
            assert request["kind"] == "command" and request["status"] == "pending"
            assert request["nativeRequestRef"]["driver"] == "acpRegistry"
            assert request["nativeRequestRef"]["nativeId"].startswith("permit-")
            assert not ctl("list")
            dispatch(
                "runtime-request.respond", requestId=request["id"], decision="accept"
            )
            finished = until(
                thread,
                lambda v: not v["pendingRequestCount"] and not v["activeRunId"],
                timeout=95,
            )
            projection = rpc("getThreadProjection", threadId=tid)
            (resolved,) = projection["runtimeRequests"]
            assert (
                resolved["id"] == request["id"]
                and resolved["status"] == "resolved"
                and resolved["decision"] == "accept"
            )
            assert finished["status"] == "completed"
            first = "".join(
                m["text"]
                for m in projection["messages"]
                if m["role"] == "assistant" and m["threadId"] == tid
            )
            (run,) = ctl("list")
            row = ctl("inspect", run["id"])
            assert row["request"]["source"] == "t3" and row["request"][
                "reference"
            ].startswith("t3fixture:")
            assert row["request"]["goal"] == goal
            blocked = allow_blocked and row['state'] == 'blocked'
            if blocked:
                row = settled_block(ctl, row, time.monotonic() + 30)
            reply = cli("thread", "send", tid, "/status", "--wait")["reply"]
            assert first.count('attempt.started') >= (1 if blocked else 2)
            for text in (first, reply):
                if blocked:
                    assert run['id'] in text and 'state=blocked' in text
                    assert 'model_failure=' + row['model_failure'] in text.splitlines()
                    assert 'delivery_hash=' not in text and 'worktree=' not in text
                    continue
                assert run["id"] in text and "state=ready" in text
                assert "delivery_hash=" + row["goal"]["delivery_hash"] in text
                assert "worktree=" + row["delivery"] in text
            assert ctl("inspect", run["id"])["attempts"] == row["attempts"]
            return run["id"]
