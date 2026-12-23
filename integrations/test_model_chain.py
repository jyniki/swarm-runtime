"""Run actual Codex + Jcode + Magpie, with all model traffic confined to synthetic loopback endpoints."""

import argparse
import hashlib
import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from pathlib import Path

from benchmark import command, env_for, service
from route_fixture import MODELS
from interval_demo import VERIFY, verify_evidence

GATEWAY_FAULTS = ('classifier_503', 'classifier_timeout', 'worker_classifier_503', 'review_classifier_503',
                  'controller_down', 'worker_down', 'gateway_down')
LIMIT_FAILURES = {'insufficient_quota': 'quota_exhausted', 'rate_limit_exceeded': 'rate_limited'}

WORK = {
    "intervals": """def normalize(data):
    out = []
    for a, b in sorted(map(tuple, data)):
        if a >= b:
            raise ValueError('empty')
        if out and a <= out[-1][1]:
            out[-1] = (out[-1][0], max(b, out[-1][1]))
        else:
            out.append((a, b))
    return out
""",
    "serialize": """def serialize(data):
    return ','.join(f'{a}:{b}' for a, b in data)
""",
}


class Upstream(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        model = req["model"]
        text = json.dumps(req.get("messages", req.get("input")))
        call = dict(
            model=model,
            path=self.path,
            effort=req.get("reasoning_effort", req.get("reasoning", {}).get("effort")),
        )
        self.server.records.append(call)
        fault = getattr(self.server, 'fault', None)
        if model == 'gpt-6.3-astra' and fault in LIMIT_FAILURES:
            call['injected'] = fault
            self.send_response(429)
            self.send_header('Content-Type', 'application/json')
            self.end_headers()
            self.wfile.write(json.dumps({'error': dict(message='fixture limit', code=fault, type=fault)}).encode())
            return
        if model == 'jev-latest' and fault in ('worker_classifier_503', 'review_classifier_503'):
            if 'Review the actual integrated patch' in text:
                phase, task = 'review', 'review'
            else:
                task = next((name for name in WORK if name + '-task' in text), None)
                phase = 'worker' if task else 'plan'
            if fault == phase + '_classifier_503':
                call['injected'] = task
                fault = 'classifier_503'
        if model == 'jev-latest' and fault == 'gateway_down':
            self.server.gateway.kill()
            return
        if model == 'jev-latest' and fault == 'classifier_timeout':
            self.server.cancel_gate.wait(60)
            return
        if model == {'classifier_503': 'jev-latest', 'worker_down': 'deepseek-flash',
                     'controller_down': 'gpt-6.3-astra'}.get(fault):
            self.send_response(503)
            self.send_header('Content-Type', 'application/json')
            self.end_headers()
            self.wfile.write(b'{"error":{"message":"fixture unavailable","type":"server_error"}}')
            return
        if getattr(self.server, 'cancel_probe', False) and model=='gpt-6.3-astra':
            self.server.plan_received.set()
            self.server.cancel_gate.wait(20)
            return
        rid = "demo-" + uuid.uuid4().hex
        if model == "jev-latest":
            # Deterministic classifier: each independent task uses a different difficulty.
            content = "4" if ("intervals-task" in text or "Review the actual integrated patch" in text) else "1"
            call["classification"] = content
        elif model == "gpt-6.3-astra":
            review = "Review the actual integrated patch" in text
            if not review:
                prompts = [part["text"] for message in req["input"] if message.get("role") == "user"
                           for part in message["content"] if "Snapshot: " in part.get("text", "")]
                prompt, = prompts
                snapshot, _ = json.JSONDecoder().raw_decode(prompt.split("Snapshot: ", 1)[1])
                call["max_tasks"] = snapshot.get("max_tasks")
            tasks = (
                []
                if review
                else [
                    dict(
                        id=name,
                        goal=name + "-task",
                        acceptance="verified",
                        write=[name + ".py"],
                        depends=[],
                        node="auto",
                        action="jcode",
                    )
                    for name in WORK
                ]
            )
            reject = self.server.repair and review and not self.server.rejected
            if reject:
                self.server.rejected = True
            elif self.server.rejected and not review:
                # Only the serialization task changed. Re-running the previous
                # pair would incorrectly dispatch the already verified writer.
                tasks[1]["goal"] += " add the requested output format docstring"
            content = json.dumps(
                dict(
                    accepted=not reject,
                    reason=("document the serialization output format" if reject
                            else "checks passed" if review else "independent tasks"),
                    tasks=tasks,
                    selections={},
                )
            )
            call["phase"] = "review" if review else "plan"
        elif model == "deepseek-flash":
            name = next(n for n in WORK if n + "-task" in text)
            done = any(m["role"] == "tool" for m in req["messages"])
            call.update(task=name, done=done)
            if not done and not self.server.rejected:
                self.server.barrier.wait(timeout=15)
            content = "done"
        else:
            self.send_error(403)
            return
        self.send_response(200)
        if req.get("stream"):
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            if self.path == "/v1/responses":
                item = dict(
                    type="message",
                    role="assistant",
                    id="msg-" + rid,
                    status="completed",
                    content=[dict(type="output_text", text=content, annotations=[])],
                )
                response = dict(
                    id=rid,
                    model=model,
                    object="response",
                    status="in_progress",
                    created_at=int(time.time()),
                    output=[],
                )
                for i, (kind, data) in enumerate(
                    [
                        ("response.created", dict(response=response)),
                        ("response.output_item.added", dict(output_index=0, item={**item, "content": []})),
                        (
                            "response.output_text.delta",
                            dict(item_id=item["id"], output_index=0, content_index=0, delta=content),
                        ),
                        ("response.output_item.done", dict(output_index=0, item=item)),
                        (
                            "response.completed",
                            dict(response={**response, "output": [item], "status": "completed"}),
                        ),
                    ]
                ):
                    self.wfile.write(
                        (
                            "event: "
                            + kind
                            + "\ndata: "
                            + json.dumps(dict(type=kind, sequence_number=i, **data))
                            + "\n\n"
                        ).encode()
                    )
                return
            delta = {"role": "assistant", "content": content}
            if model == "deepseek-flash" and not done:
                source = WORK[name]
                if self.server.rejected and name == "serialize":
                    source = source.replace("    return", '    """Encode pairs as comma-separated start:end intervals."""\n    return')
                args = json.dumps(dict(file_path=name + ".py", content=source, intent="implement task"))
                delta = {
                    "role": "assistant",
                    "tool_calls": [
                        {
                            "index": 0,
                            "id": "call_" + name,
                            "type": "function",
                            "function": {"name": "write", "arguments": args},
                        }
                    ],
                }
            for d, reason in [(delta, None), ({}, "tool_calls" if delta.get("tool_calls") else "stop")]:
                chunk = dict(
                    id=rid,
                    model=model,
                    created=int(time.time()),
                    object="chat.completion.chunk",
                    choices=[dict(index=0, delta=d, finish_reason=reason)],
                )
                self.wfile.write(("data: " + json.dumps(chunk) + "\n\n").encode())
            self.wfile.write(b"data: [DONE]\n\n")
        else:
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            chunk = dict(
                id=rid,
                object="chat.completion",
                model=model,
                created=int(time.time()),
                choices=[
                    dict(index=0, message=dict(role="assistant", content=content), finish_reason="stop")
                ],
            )
            self.wfile.write(json.dumps(chunk).encode())


def submit(ctl, env, root, studio_dir):
    if studio_dir:
        swift_env = dict(
            PATH=os.environ["PATH"],
            SWARM_HOME=env["SWARM_HOME"],
            STUDIO_TEST_ADDRESS=env["SWARM_ADDR"],
            STUDIO_TEST_MODE="modelchain",
            HOME=str(root),
            LANG="en_US.UTF-8",
        )
        for key in ("TMPDIR", "USER", "DEVELOPER_DIR", "SDKROOT"):
            if key in os.environ:
                swift_env[key] = os.environ[key]
        subprocess.run(
            ["swift", "test", "--filter", "BridgeTests"],
            cwd=studio_dir,
            env=swift_env,
            check=True,
            timeout=160,
        )
        return ctl("list")[0]["id"]
    else:
        return ctl(
            "run",
            "--project",
            "demo",
            "--mode",
            "local",
            "--checks",
            "verify",
            "--key",
            "synthetic",
            "区间规范化与序列化",
        )["id"]


def verify(ctl, cmd, root, rid, check, entry, calls):
    run = settled_run(ctl, rid)
    if run['state'] == 'blocked':
        evidence = ctl('evidence', rid)
        assert evidence['run_id'] == run['id'] == rid and evidence['state'] == 'blocked'
        failures = {row.get('failure') for row in evidence['calls'] if row.get('failure')}
        known = {'classification_unverified', 'classification failed', 'gateway rejected',
                 'gateway unavailable', 'quota_exhausted', 'rate_limited', 'limit_unspecified'}
        failure = next(iter(failures)) if len(failures) == 1 and failures <= known else 'unresolved'
        return dict(status='BLOCKED', models='synthetic', entry=entry, run=rid,
                    gateway=check['routing']['magpie_cli_version'], failure=failure,
                    workers=sum(a['kind'] == 'worker' for a in run['attempts']),
                    generation_requests=sum(r['model'] != 'jev-latest' for r in calls))
    assert run["state"] == "ready" and run["request"]["checks"] == ["verify"]
    assert run["goal"]["autonomy"] == "L3" and run["goal"]["verified"]
    assert run["goal"].get("accepted", False) == (entry == "Studio bridge")
    assert run["request"]["commander"] == "codex"
    assert len(ctl("list")) == 1
    assert [a["kind"] for a in run["attempts"]] == ["plan", "worker", "worker", "integration", "review"]
    assert all(a["status"] == "done" for a in run["attempts"])
    assert [a["result"].get("jcode_write_calls") for a in run["attempts"]] == [None, 1, 1, None, None]
    assert not cmd("git", "status", "--porcelain")
    work = Path(run["delivery"])
    assert work.is_relative_to(root / "trees")
    assert cmd(sys.executable, "-B", work / "verify.py").strip() == "verified"
    patch = cmd(
        "git", "-C", work, "diff", "--cached", "--binary", "--no-renames", "--full-index", "HEAD", "--"
    )
    assert hashlib.sha256(patch.encode()).hexdigest() == run["goal"]["delivery_hash"]
    report = ctl("evidence", rid)
    verify_evidence(run, report)
    assert report["configured_checks_passed"] and len(report["calls"]) == 6
    for row in report["calls"]:
        assert row["policy_fingerprint"] == check["routing"]["policy_fingerprint"]
        assert row["sent_model"] == MODELS[row["requested_model"]]
        assert row["served_model"] == row["sent_model"].split("/")[1]
        assert row["http_status"] == 200 and row["sent_effort"] != "unknown"
        assert row["effective_effort"] == "unknown" and row["reported_usd"] is None
    classify = [r for r in calls if r["model"] == "jev-latest"]
    assert len(classify) == 4, classify
    controller = [r for r in calls if r["model"] == "gpt-6.3-astra"]
    assert [r["phase"] for r in controller] == ["plan", "review"]
    assert controller[0]["max_tasks"] == len(WORK), controller
    assert [r["effort"] for r in controller] == ["low", "xhigh"]
    for name, level in [("intervals", "max"), ("serialize", "low")]:
        worker = [(r["done"], r["effort"]) for r in calls if r.get("task") == name]
        assert worker == [(False, level), (True, level)], worker
    assert sorted(r["sent_effort"] for r in report["calls"]) == sorted(
        r["effort"] for r in calls if r["model"] != "jev-latest"
    )
    return dict(status="PASS", models="synthetic", entry=entry, run=rid,
                gateway=check["routing"]["magpie_cli_version"], runs=1, workers=2, integrations=1,
                turns=len(classify), generation_requests=len(report["calls"]),
                delivery_hash=run["goal"]["delivery_hash"], observed=calls)


def verify_repair(ctl, cmd, root, rid, calls):
    run = ctl("wait", rid, "120")
    goal = run["goal"]
    assert len(ctl("list")) == 1 and run["state"] == "ready" and goal["verified"]
    assert run["revision"] == 2 and goal["revision"] == 1 and goal["repairs"] == 1
    assert goal["repairs_log"][0]["kind"] == "review_rejected"
    assert goal["revisions"][0]["delivery_hash"] != goal["delivery_hash"]
    assert not cmd("git", "status", "--porcelain")
    work = Path(run["delivery"])
    assert work.is_relative_to(root / "trees")
    patch = cmd("git", "-C", work, "diff", "--cached", "--no-renames", "--binary", "--full-index", "HEAD", "--")
    assert hashlib.sha256(patch.encode()).hexdigest() == goal["delivery_hash"]
    assert "comma-separated" in patch and cmd(sys.executable, "-B", work / "verify.py").strip() == "verified"
    workers = [a for a in run["attempts"] if a["kind"] == "worker"]
    reused = [a for a in run["attempts"] if a["kind"] == "reuse"]
    integrations = [a for a in run["attempts"] if a["kind"] == "integration"]
    assert len(reused) == 1 and reused[0]["task"] == "intervals"
    assert reused[0]["reused_from"] == next(a["id"] for a in workers if a["task"] == "intervals")
    assert [a["task"] for a in workers] == ["intervals", "serialize", "serialize"]
    assert all(a["result"].get("jcode_write_calls") == 1 for a in workers)
    assert "jcode_write_calls" not in reused[0]["result"]
    assert len(integrations) == 2 and all(a["status"] == "done" for a in integrations)
    assert integrations[0]["check_receipts"] != integrations[1]["check_receipts"]
    assert goal["evidence"][0]["attempt"] == integrations[-1]["id"]
    assert [x["phase"] for x in calls if "phase" in x] == ["plan", "review", "plan", "review"]
    assert [x["max_tasks"] for x in calls if x.get("phase") == "plan"] == [len(WORK)] * 2
    assert len(ctl("evidence", rid)["calls"]) == 10
    print(json.dumps(dict(status="PASS", models="synthetic", entry="CLI review repair", runs=1,
                          workers=3, reused=1, integrations=2, repairs=1, delivery_hash=goal["delivery_hash"])))


def configure_gateway(cmd, root, upstream_port):
    def mag(*args):
        return cmd("magpie", *args)

    if "no routing groups" not in mag("groups") or not (root / "cfg/magpie").is_dir():
        raise RuntimeError("Magpie isolation check failed")
    for name, model in [
        ("deepseek", "deepseek-flash"),
        ("openai", "gpt-6.3-astra"),
        ("jevgo", "jev-latest"),
    ]:
        mag(
            "provider",
            "add",
            name,
            f"url=http://127.0.0.1:{upstream_port}/v1",
            f"responses=http://127.0.0.1:{upstream_port}/v1",
            "key=synthetic-" + name,
            "list=off",
            "models=" + model,
        )
    mag('provider', 'set', 'openai', 'errors=pass')
    for group, model in MODELS.items():
        name = group.split("/")[1]
        mag("group", "add", name, "models=" + model, "routing=order", "stays=turn")
        mag("group", "set", name, "classifier=jevgo/jev-latest", "effort=auto")


def limit_result(code, row):
    calls = row['calls']
    stopped = (row['fault'] == code and row['models'] == 'synthetic' and row['state'] == 'blocked'
               and row['verified'] is False and row['delivered'] is False
               and [tuple(a) for a in row['attempts']] == [('plan', 'failed')]
               and row['upstream'] == ['jev-latest', 'gpt-6.3-astra'] and row['injected'] == [code]
               and row['failed'] == ['controller'] and len(calls) == 1
               and calls[0]['kind'] == 'controller' and calls[0]['http_status'] == 429)
    return stopped, stopped and calls[0].get('failure') == LIMIT_FAILURES[code]


def fault_passed(fault, row):
    if (fault not in GATEWAY_FAULTS or row['state'] != 'blocked'
            or row['verified'] is not False or row['delivered'] is not False):
        return False
    receipt = [(c['kind'], bool(c.get('failure')) or c['http_status'] != 200) for c in row['calls']]
    expected = [('controller', True)]
    if fault in ('worker_down', 'worker_classifier_503'):
        expected = [('controller', False), ('worker', True), ('worker', True)]
    elif fault == 'review_classifier_503':
        expected = [('controller', False)] + [('worker', False)] * 4 + [('controller', True)]
    if receipt != expected or [kind for kind, failed in receipt if failed] != row['failed']:
        return False
    calls = row['upstream']
    attempts = [tuple(a) for a in row['attempts']]
    if not calls or calls[0] != 'jev-latest':
        return False
    if fault in ('worker_classifier_503', 'review_classifier_503'):
        if calls[:2] != ['jev-latest', 'gpt-6.3-astra']:
            return False
        injected = row.get('injected', [])
        if fault == 'worker_classifier_503':
            return (attempts == [('plan', 'done'), ('worker', 'failed'), ('worker', 'failed')]
                    and set(injected) == set(WORK)
                    and calls[2:] == ['jev-latest'] * len(injected))
        return (attempts == [('plan', 'done'), ('worker', 'done'), ('worker', 'done'),
                             ('integration', 'done'), ('review', 'failed')]
                and set(injected) == {'review'}
                and sorted(calls[2:8]) == ['deepseek-flash'] * 4 + ['jev-latest'] * 2
                and calls[8:] == ['jev-latest'] * len(injected))
    if fault == 'worker_down':
        return (attempts == [('plan', 'done'), ('worker', 'failed'), ('worker', 'failed')]
                and calls.count('gpt-6.3-astra') == 1
                and calls.count('deepseek-flash') >= 2
                and set(calls) == {'jev-latest', 'gpt-6.3-astra', 'deepseek-flash'})
    expected = {'jev-latest', 'gpt-6.3-astra'} if fault == 'controller_down' else {'jev-latest'}
    return attempts == [('plan', 'failed')] and set(calls) == expected


def settled_run(ctl, rid):
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline:
        run = ctl('inspect', rid)
        if run['state'] in ('ready', 'blocked', 'cancelled', 'waiting', 'paused') and not any(
            a['status'] == 'running' for a in run['attempts']
        ):
            return run
        time.sleep(0.35)
    raise TimeoutError('model chain did not settle')


def observe_fault(ctl, cmd, rid, check, server):
    run = settled_run(ctl, rid)
    evidence = ctl('evidence', rid)
    assert len(ctl('list')) == 1 and not cmd('git', 'status', '--porcelain')
    assert run['id'] == evidence['run_id'] == rid and run['state'] == evidence['state']
    row = dict(fault=server.fault, models='synthetic', gateway=check['routing']['magpie_cli_version'],
               run=rid, state=run['state'], verified=run['goal']['verified'], delivered=bool(evidence['delivery_hash']),
               attempts=[(a['kind'], a['status']) for a in run['attempts']],
               upstream=[r['model'] for r in server.records],
               injected=[r['injected'] for r in server.records if 'injected' in r],
               failed=[c['kind'] for c in evidence['calls'] if c.get('failure') or c['http_status'] != 200],
               calls=[{k: c.get(k) for k in ('kind', 'requested_effort', 'sent_effort', 'target_effort',
                                             'served_model', 'http_status', 'failure')} for c in evidence['calls']])
    return row


def gateway_control(exe):
    return exercise(exe, control=True)


def gateway_results(exe):
    for case in GATEWAY_FAULTS:
        row = exercise(exe, fault=case)
        row['passed'] = fault_passed(case, row)
        yield row


def limit_results(exe):
    for code in LIMIT_FAILURES:
        row = exercise(exe, fault=code)
        row['stopped_once'], row['cause_confirmed'] = limit_result(code, row)
        yield row


def exercise(exe, studio_dir=None, t3=False, *, multica=None, orca=False, repair=False, cancel_probe=False, fault=None, control=False):
    if sum(map(bool, (studio_dir, t3, multica, orca, repair, fault, control))) > 1:
        raise ValueError("Each test must use exactly one entry point")
    with (
        tempfile.TemporaryDirectory(prefix="swarm-studio-models-") as tmp,
        http.server.ThreadingHTTPServer(("127.0.0.1", 0), Upstream) as server,
    ):
        root = Path(tmp).resolve()
        env = env_for(root)
        repo = root / "demo"
        repo.mkdir()
        if cancel_probe and not multica:
            raise ValueError('Multica fixture required')
        server.cancel_probe = cancel_probe
        server.fault = fault
        server.plan_received = threading.Event()
        server.cancel_gate = threading.Event()
        server.records = []
        server.repair, server.rejected = repair, False
        server.barrier = threading.Barrier(2)

        def cmd(*args):
            return command(list(args), env, repo, timeout=140)

        def ctl(*args):
            return json.loads(cmd(exe, *args))

        configure_gateway(cmd, root, server.server_port)
        cmd("git", "init", "-q")
        (repo / "verify.py").write_text(VERIFY)
        cmd("git", "add", "verify.py")
        cmd(
            "git", "-c", "user.name=fixture", "-c", "user.email=test@example.invalid", "commit", "-qm", "base"
        )
        cmd(exe, "init", "--project", repo)
        cf = root / "state/config.json"
        cfg = json.loads(cf.read_text())
        cfg.update(
            magpie="http://" + env["MAGPIE_ADDR"] + "/v1",
            roots=[],
            workspace="git",
            worktrees=str(root / "trees"),
            jcode_tools="write",
            checks={"verify": [sys.executable, "-B", "verify.py"]},
            project_checks={"demo": ["verify"]},
            require_checks=True,
            max_tasks=len(WORK),
            max_inference_requests=24 if repair else 16,
            timeout_seconds=50,
        )
        cf.write_text(json.dumps(cfg))
        if studio_dir or multica or orca:
            cmd(exe, "multica" if multica else "orca" if orca else "studio", "grant", "demo", "--control")
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with service(["magpie", "serve"], env, root, env["MAGPIE_ADDR"]) as gateway:
                server.gateway = gateway
                check = ctl("route-check")
                assert check["route_available"]
                with service([exe, "serve"], env, root, env["SWARM_ADDR"]):
                    if multica:
                        entry = "Multica Profile"
                        if cancel_probe:
                            multica(ctl, env, root, plan_received=server.plan_received)
                            assert any(row['model']=='gpt-6.3-astra' for row in server.records)
                            assert not any(row['model']=='deepseek-flash' for row in server.records)
                            assert not cmd('git','status','--porcelain')
                            print("PASS: Multica member cancelled during controller inference; no Worker, delivery or replay")
                            return
                        rid = multica(ctl, env, root)
                    elif orca:
                        from model_chain_orca import submit_orca
                        entry = "Orca MCP (simulated identity)"
                        rid = submit_orca(exe, ctl, env, root)
                    elif t3:
                        from model_chain_t3 import submit_t3

                        entry = "T3 ACP"
                        rid = submit_t3(exe, ctl, env, root)
                    else:
                        entry = "Studio bridge" if studio_dir else "CLI"
                        rid = submit(ctl, env, root, studio_dir)
                    if fault:
                        return observe_fault(ctl, cmd, rid, check, server)
                    if repair:
                        verify_repair(ctl, cmd, root, rid, server.records)
                    else:
                        result = verify(ctl, cmd, root, rid, check, entry, server.records)
                        if control:
                            return result
                        print(json.dumps(result))
                        if result['status'] != 'PASS':
                            raise RuntimeError('model chain blocked: ' + result['failure'])
        finally:
            server.cancel_gate.set()
            server.shutdown()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, nargs="?", default=Path("bin/swarmctl"))
    entry = parser.add_mutually_exclusive_group()
    entry.add_argument('--limit-faults', action='store_true', help='Check controller quota and rate limits separately')
    entry.add_argument("--gateway-faults", action="store_true", help="Require isolated gateway outages to stop delivery")
    entry.add_argument("--repair", action="store_true", help="Inject one rejected review and verify incremental repair")
    entry.add_argument("--orca", action="store_true", help="Use Orca MCP with an isolated identity fixture")
    entry.add_argument("--t3", action="store_true", help="Use a temporary T3 host with ACP approval")
    entry.add_argument(
        "--studio-dir", type=Path, help="Run the Swift Studio BridgeTests instead of CLI submission"
    )
    args = parser.parse_args()
    if not __debug__:
        parser.error("Python assertions required")
    if args.limit_faults:
        passed = True
        for row in limit_results(args.binary.resolve(strict=True)):
            print(json.dumps(row), flush=True)
            passed &= row['cause_confirmed']
        sys.exit(0 if passed else 1)
    if args.gateway_faults:
        passed = True
        for row in gateway_results(args.binary.resolve(strict=True)):
            print(json.dumps(row), flush=True)
            passed &= row['passed']
        sys.exit(0 if passed else 1)
    exercise(
        args.binary.resolve(strict=True),
        args.studio_dir.resolve(strict=True) if args.studio_dir else None,
        args.t3,
        orca=args.orca,
        repair=args.repair,
    )
