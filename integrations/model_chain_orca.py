"""Real stdio MCP client and Runtime, synthetic bot identity and upstreams."""

import json
import os
import subprocess
import sys
import time
import uuid

from fixture import settled_block


def observe_delivery(ctl, rid, *, allow_blocked=False):
    deadline = time.monotonic() + 225
    while time.monotonic() < deadline:
        row = ctl("inspect", rid)
        if allow_blocked and row['id'] == rid and row['state'] == 'blocked' and row.get('model_failure'):
            return settled_block(ctl, row, deadline)
        if row["id"] != rid or row["state"] in ("blocked", "cancelled", "paused", "waiting"):
            raise RuntimeError("Orca delivery not available")
        if row["state"] == "ready":
            return row
        time.sleep(0.5)
    raise TimeoutError("Orca delivery deadline")


def submit_orca(exe, ctl, env, root, *, goal="区间规范化与序列化", allow_blocked=False):
    host = root / "orca"
    host.write_text(
        f"#!{sys.executable}\n"
        + """import sys
from pathlib import Path
assert sys.argv[1] == 'bot' and sys.argv[3:] == ['--environment','local','--json']
print(Path(__file__).with_name(sys.argv[2]+'.json').read_text())
"""
    )
    host.chmod(0o700)
    bot, first, second = [str(uuid.uuid4()) for _ in range(3)]

    meta = {"runtimeId": str(uuid.uuid4())}

    def context(*ids, owner=bot):
        rows = [{"self": True, "id": i, "closed": False} for i in ids]
        (root / "chats.json").write_text(
            json.dumps({"ok": True, "_meta": meta, "result": {"bot": "demo", "chats": rows}})
        )
        (root / "list.json").write_text(
            json.dumps(
                {"ok": True, "_meta": meta, "result": {"bots": [{"id": owner, "name": "demo", "paused": False}]}}
            )
        )

    def tool(name, expect_error=False, **arguments):
        rpc = {
            "jsonrpc": "2.0",
            "id": 1,
            "method": "tools/call",
            "params": {"name": name, "arguments": arguments},
        }
        raw = subprocess.check_output(
            [exe, "orca-mcp", "--bot", bot, "--project", "demo", "--allow-runs"],
            cwd=root,
            env=dict(env, PATH=str(root) + os.pathsep + env["PATH"]),
            input=json.dumps(rpc) + "\n",
            text=True,
            timeout=30,
        )
        res = json.loads(raw)["result"]
        assert res["isError"] == expect_error, name
        if not expect_error:
            return json.loads(res["content"][0]["text"])

    request = {"goal": goal, "key": "native-request"}
    context(first, second)
    tool("goal_start", True, **request)
    context(first, owner=second)
    tool("goal_start", True, **request)
    context(first)
    tool("goal_start", True, **request, conversation=second)
    tool("goal_status", True)
    assert not ctl("list")
    rid = tool("goal_start", **request)["id"]
    assert tool("goal_start", **request)["id"] == rid
    context(second)
    tool("goal_status", True)
    before = observe_delivery(ctl, rid, allow_blocked=allow_blocked)
    for _ in range(3):
        context(first)
        report = tool("goal_status")
        assert report['id'] == rid and report['state'] == before['state']
        if before['state'] == 'blocked':
            assert report['model_failure'] == before['model_failure'] and report['verified'] is False
            assert not {'worktree', 'delivery_hash', 'checks'} & report.keys()
        else:
            assert report['verified'] and report['worktree'] == before['delivery']
            assert report['delivery_hash'] == before['goal']['delivery_hash']
        context(second)
        tool("goal_status", True)
    assert ctl("inspect", rid)["attempts"] == before["attempts"]
    return rid
