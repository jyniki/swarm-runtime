"""Run actual Codex + Jcode, with all model traffic confined to synthetic loopback endpoints."""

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

from route_fixture import KEYS, MODELS, command, endpoints, env_for, service
from fixture import worker_overlap_ns
from interval_demo import VERIFY, verify_demo_writes, verify_evidence, verify_routes

GATEWAY_FAULTS = ('controller_down', 'worker_down', 'review_down', 'wrong_model', 'gateway_down')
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

    def do_GET(self):
        self.server.records.append(dict(model='unexpected GET'))
        self.send_error(405)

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
        role = {'gpt-6.3-astra': 'controller', 'deepseek-flash': 'worker'}.get(model)
        if (not role or self.headers.get('Authorization') != 'Bearer ' + KEYS[f'SWARM_{role.upper()}_KEY']
                or self.path != ('/v1/responses' if role == 'controller' else '/v1/chat/completions')):
            call['model'] = 'unexpected route'
            self.send_error(400)
            return
        fault = getattr(self.server, 'fault', None)
        if model == 'gpt-6.3-astra' and fault in LIMIT_FAILURES:
            call['injected'] = fault
            self.send_response(429)
            self.send_header('Content-Type', 'application/json')
            self.end_headers()
            self.wfile.write(json.dumps({'error': dict(message='fixture limit', code=fault, type=fault)}).encode())
            return
        review = role == 'controller' and 'Review the actual integrated patch' in text
        task = ('review' if review else 'plan') if role == 'controller' else next(n for n in WORK if n + '-task' in text)
        if review and fault in ('review_timeout', 'review_408') and not self.server.rejected:
            self.server.rejected = True
            call['phase'] = 'timeout'
            if fault == 'review_408':
                self.send_error(408)
                return
            self.send_response(200)
            self.send_header('Content-Type', 'text/event-stream')
            self.end_headers()
            self.wfile.write(b': pending\n\n')
            self.wfile.flush()
            self.server.cancel_gate.wait(30)
            return
        if task == 'plan' and fault == 'gateway_down':
            call['injected'] = task
            self.close_connection = True
            return
        if ((task == 'plan' and fault == 'controller_down') or (review and fault == 'review_down')
                or (role == 'worker' and fault == 'worker_down')):
            call['injected'] = task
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
        if model == "gpt-6.3-astra":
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
                        acceptance=VERIFY if name == "intervals" else "verified",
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
            name = task
            done = any(m["role"] == "tool" for m in req["messages"])
            call.update(task=name, done=done)
            if not done and not self.server.rejected:
                self.server.barrier.wait(timeout=15)
                if fault == 'worker_quota':
                    if name == 'intervals':
                        call['injected'] = name
                        self.send_response(429)
                        self.send_header('Content-Type', 'application/json')
                        self.end_headers()
                        self.wfile.write(b'{"error":{"code":"insufficient_quota"}}')
                        self.wfile.flush()
                        self.server.quota_sent.set()
                        return
                    assert self.server.quota_sent.wait(10)
                    time.sleep(1)
            content = "done"
        else:
            self.send_error(403)
            return
        if task == 'plan' and fault == 'wrong_model':
            call['injected'] = task
            model = 'unconfigured-model'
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
                            dict(response={**response, "output": [item], "status": "completed",
                                           "reasoning": {"effort": "low"},
                                           "usage": {"input_tokens": 50, "output_tokens": 30, "total_tokens": 80,
                                                     "output_tokens_details": {"reasoning_tokens": 7}}}),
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
                    if fault == 'wrong_model':
                        return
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
            assert req["stream_options"]["include_usage"] is True
            usage = dict(prompt_tokens=50, completion_tokens=30, total_tokens=80, completion_tokens_details=dict(reasoning_tokens=0))
            self.wfile.write(("data: " + json.dumps(dict(chunk, choices=[], usage=usage)) + "\n\n").encode())
            self.wfile.write(b"data: [DONE]\n\n")
        else:
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            chunk = dict(
                id=rid,
                object="chat.completion",
                usage=dict(prompt_tokens=50, completion_tokens=30, total_tokens=80, completion_tokens_details=dict(reasoning_tokens=0)),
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
        known = {'responses_required', 'gateway rejected',
                 'gateway unavailable', 'quota_exhausted', 'rate_limited', 'limit_unspecified',
                 'response_truncated', 'response_invalid', 'response_empty', 'response_incomplete', 'response_failed'}
        indices = [i for i, a in enumerate(run['attempts'], 1)
                   if a['status'] == 'failed' and a['id'] == run.get('blocking_attempt')]
        routes = [row for row in evidence['calls'] if row['revision'] == run['revision']
                  and indices == [row.get('attempt_index')]]
        raw = routes[-1].get('failure') if routes else None
        failure = raw.replace(' ', '_') if raw in known and raw.replace(' ', '_') == run.get('model_failure') else 'unresolved'
        return dict(status='BLOCKED', models='synthetic', entry=entry, run=rid,
                    gateway=check['routing']['provider_version'], failure=failure,
                    workers=sum(a['kind'] == 'worker' for a in run['attempts']),
                    generation_requests=len(calls))
    assert run["state"] == "ready" and run["request"]["checks"] == ["verify"]
    assert run["goal"]["autonomy"] == "L3" and run["goal"]["verified"]
    assert run["goal"].get("accepted", False) == (entry == "Studio bridge")
    assert run["request"]["commander"] == "codex"
    assert len(ctl("list")) == 1
    assert [a["kind"] for a in run["attempts"]] == ["plan", "worker", "worker", "integration", "review"]
    assert all(a["status"] == "done" for a in run["attempts"])
    workers = [a for a in run['attempts'] if a['kind'] == 'worker']
    overlap = worker_overlap_ns(workers)
    verify_demo_writes(workers)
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
        assert row["sent_model"] == row["requested_model"] == MODELS[row["kind"]]
        assert row["served_model"] == row["sent_model"].split("/")[1]
        assert row["http_status"] == 200 and row["sent_effort"] != "unknown"
        assert "effective_effort" not in row and row["reported_usd"] is None
        assert row["reported_tokens"] == 80 and row["mapped_effort"] == row["sent_effort"]
        assert row["effort_issue"] == "none"
        assert (row["reported_effort"], row["reasoning_tokens"], row["verification"]) == (
            ("low", 7, "reported" if row["sent_effort"] == "low" else "conflict") if row["kind"] == "controller" else ("unknown", 0, "sent"))
    assert len(calls) == len(report['calls']) == run['inference_requests'] == 6
    verify_routes(run['attempts'], report['calls'], check['routing'])
    controller = [r for r in calls if r["model"] == "gpt-6.3-astra"]
    assert [r["phase"] for r in controller] == ["plan", "review"]
    assert controller[0]["max_tasks"] == len(WORK), controller
    assert controller[1]['effort'] == 'high'
    for name, reason in [('intervals', 'acceptance'), ('serialize', 'acceptance')]:
        worker = [(r['done'], r['effort']) for r in calls if r.get('task') == name]
        assert worker == [(False, 'high'), (True, 'high')], worker
        attempt, = [a for a in run['attempts'] if a['task'] == name]
        assert [r['effort_reason'] for r in attempt['result']['routes']] == [reason] * 2
    turns = {(r['attempt_index'], r['turn']) for r in report['calls']}
    assert len(turns) == 4
    observed = [(r['model'], r['effort']) for r in calls]
    assert observed == [(r['served_model'], r['sent_effort']) for r in report['calls']]
    return dict(status="PASS", models="synthetic", entry=entry, run=rid,
                gateway=check["routing"]["provider_version"], runs=1, workers=2, integrations=1,
                turns=len(turns), generation_requests=len(calls), requests=run["inference_requests"], worker_overlap_ns=overlap,
                delivery_hash=run["goal"]["delivery_hash"], observed=calls)


def verify_repair(ctl, cmd, root, rid, calls):
    run = ctl("wait", rid, "120")
    goal = run["goal"]
    assert len(ctl("list")) == 1 and run["state"] == "ready" and goal["verified"]
    assert run["revision"] == 2 and goal["revision"] == 1 and goal["repairs"] == 1
    repair, = goal["repairs_log"]
    assert (repair["kind"], repair["progress"], repair["reason"], repair["strategy"]) == (
        "review_rejected", "unknown", "first_observation", "replan")
    defect = repair["defect"]
    assert (defect["expected"], defect["actual"]) == ("review_accepted", "review_rejected")
    assert defect["artifacts"] == [goal["revisions"][0]["delivery_hash"]]
    assert len(bytes.fromhex(defect["evidence"])) == 32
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
    report = ctl("evidence", rid)
    assert len(report["calls"]) == len(calls) == run["inference_requests"] == 10
    assert [r['effort_reason'] for r in report['calls'] if r['revision'] == 2] == ['revision'] * 4
    assert [(r['model'], r['effort']) for r in calls] == [(r['served_model'], r['sent_effort']) for r in report['calls']]
    print(json.dumps(dict(status="PASS", models="synthetic", entry="CLI review repair", runs=1,
                          workers=3, reused=1, integrations=2, repairs=1, delivery_hash=goal["delivery_hash"])))


def gateway_failure_effort_valid(call):
    if (call.get('effort_issue') != 'none' or call.get('reported_effort') != 'unknown'
            or 'effective_effort' in call or 'evidence_source' in call or 'reasoning_tokens' not in call
            or call['reasoning_tokens'] is not None):
        return False
    if call['http_status'] == 0:
        return call.get('sent_effort') == call.get('verification') == 'unknown'
    return (call.get('verification') == 'sent' and call.get('sent_effort') == call.get('mapped_effort')
            and call.get('sent_effort') in ('low', 'medium', 'high', 'xhigh', 'max'))


def limit_result(code, row):
    calls = row['calls']
    stopped = (row['fault'] == code and row['models'] == 'synthetic' and row['state'] == 'blocked'
               and row['verified'] is False and row['delivered'] is False
               and [tuple(a) for a in row['attempts']] == [('plan', 'failed')]
               and type(row.get('requests')) is int and row['requests'] == 1
               and row['upstream'] == ['gpt-6.3-astra'] and row['injected'] == [code]
               and row['failed'] == ['controller'] and len(calls) == 1
               and calls[0]['kind'] == 'controller' and calls[0]['http_status'] == 429)
    return stopped, stopped and calls[0].get('failure') == LIMIT_FAILURES[code] and gateway_failure_effort_valid(calls[0])


def fault_passed(fault, row):
    if (fault not in GATEWAY_FAULTS or row['state'] != 'blocked' or row['verified'] is not False
            or row['delivered'] is not False or type(row.get('requests')) is not int
            or row['requests'] != len(row['calls'])):
        return False
    attempts = [('plan', 'failed')]
    injected = ['plan']
    expected = [('controller', 503, 'gateway rejected')]
    if fault == 'worker_down':
        attempts = [('plan', 'done'), ('worker', 'failed'), ('worker', 'failed')]
        injected = sorted(WORK)
        expected = [('controller', 200, None)] + [('worker', 503, 'gateway rejected')] * 2
    elif fault == 'review_down':
        attempts = [('plan', 'done'), ('worker', 'done'), ('worker', 'done'), ('integration', 'done'), ('review', 'failed')]
        injected = ['review']
        expected = [('controller', 200, None)] + [('worker', 200, None)] * 4 + expected
    elif fault == 'wrong_model':
        expected = [('controller', 200, 'unexpected upstream model')]
    elif fault == 'gateway_down':
        expected = [('controller', 0, 'gateway unavailable')]
    return ([(c['kind'], c['http_status'], c.get('failure')) for c in row['calls']] == expected
            and all(gateway_failure_effort_valid(c) for c in row['calls'] if c.get('failure'))
            and row['failed'] == [role for role, _, failure in expected if failure]
            and [tuple(a) for a in row['attempts']] == attempts
            and sorted(row.get('injected', [])) == injected
            and row['upstream'] == [MODELS[role].partition('/')[2] for role, _, _ in expected])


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


def verify_review_timeout(ctl, cmd, rid, server):
    first = settled_run(ctl, rid)
    assert first['state'] == 'blocked' and not first['goal'].get('verified')
    old = first['attempts']
    assert [a['kind'] for a in old] == ['plan', 'worker', 'worker', 'integration', 'review']
    assert [a['status'] for a in old] == ['done'] * 4 + ['failed']
    route, = old[-1]['result']['routes']
    if server.fault == 'review_408':
        assert old[-1]['failure_class'] == 'execution_failed'
        assert route['status'] == 408 and route['failure'] == 'gateway rejected'
    else:
        assert old[-1]['failure_class'] == 'review_timeout'
        assert route['status'] == 200 and route['failure'] == 'response_truncated'
    patch = old[-2]['result']['sha256']
    count = len(server.records)
    assert count == 6 and server.records[-1]['phase'] == 'timeout'
    server.cancel_gate.set()
    args = ('retry-review', rid, old[-1]['id'], patch, '--key', 'checked-review')
    ctl(*args)
    restored = settled_run(ctl, rid)
    assert restored['state'] == 'ready' and restored['goal']['verified'] and not restored['goal'].get('accepted')
    assert restored['goal']['delivery_hash'] == patch and restored['delivery'] == first['delivery']
    assert restored['attempts'][:4] == old[:4] and len(restored['attempts']) == 6
    assert restored['attempts'][4]['status'] == 'superseded'
    assert restored['attempts'][5]['kind'] == 'review' and restored['attempts'][5]['status'] == 'done'
    repair, = restored['goal']['repairs_log']
    assert repair['kind'] == repair['reason'] == 'review_timeout'
    assert repair['action'] == 'retry_review' and repair['attempt'] == old[-1]['id'] and repair['defect']['artifacts'] == [patch]
    ctl(*args)
    assert ctl('inspect', rid)['attempts'] == restored['attempts'] and len(ctl('list')) == 1
    assert len(server.records) == count + 1 and server.records[-1]['phase'] == 'review'
    assert not cmd('git', 'status', '--porcelain')
    return dict(run=rid, models='synthetic', workers=2, integrations=1, reviews=2, calls=len(server.records),
                before=first['state'], after=restored['state'], repair=repair, delivery_sha256=patch, replay_requests=0)


def observe_fault(ctl, cmd, rid, check, server):
    run = settled_run(ctl, rid)
    evidence = ctl('evidence', rid)
    assert len(ctl('list')) == 1 and not cmd('git', 'status', '--porcelain')
    assert run['id'] == evidence['run_id'] == rid and run['state'] == evidence['state']
    if server.fault == 'worker_quota':
        assert run['state'] == 'blocked' and run['model_failure'] == 'quota_exhausted'
        assert run['goal']['repairs'] == 0 and not run['goal']['verified'] and not evidence['delivery_hash']
        assert [(a['kind'], a['status']) for a in run['attempts']] == [
            ('plan', 'done'), ('worker', 'failed'), ('worker', 'failed')]
        assert next(a['task'] for a in run['attempts'] if a['id'] == run['blocking_attempt']) == 'intervals'
        assert run['inference_requests'] == len(server.records) == 3
        assert sorted(c['http_status'] for c in evidence['calls']) == [200, 200, 429]
        assert sorted((r['task'], r['done']) for r in server.records if 'task' in r) == [
            ('intervals', False), ('serialize', False)]
    row = dict(fault=server.fault, models='synthetic', gateway=check['routing']['provider_version'],
               run=rid, state=run['state'], verified=run['goal']['verified'], delivered=bool(evidence['delivery_hash']),
               attempts=[(a['kind'], a['status']) for a in run['attempts']],
               requests=run['inference_requests'], upstream=[r['model'] for r in server.records],
               injected=[r['injected'] for r in server.records if 'injected' in r],
               failed=[c['kind'] for c in evidence['calls'] if c.get('failure') or c['http_status'] != 200],
               calls=[{k: c.get(k) if k == 'failure' else c[k] for k in ('kind', 'agent', 'provider', 'protocol', 'requested_model',
                                             'requested_effort', 'sent_effort', 'target_effort',
                                             'mapped_effort', 'reported_effort', 'reasoning_tokens', 'effort_issue', 'verification',
                                             'effort_reason', 'sent_model', 'served_model', 'http_status', 'failure')} for c in evidence['calls']])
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
        server.quota_sent = threading.Event()

        def cmd(*args):
            return command(list(args), env, repo, timeout=140)

        def ctl(*args):
            return json.loads(cmd(exe, *args))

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
            providers=endpoints(f"http://127.0.0.1:{server.server_port}/v1"),
            roots=[],
            workspace="git",
            worktrees=str(root / "trees"),
            jcode_tools="write",
            checks={"verify": [sys.executable, "-B", "verify.py"]},
            project_checks={"demo": ["verify"]},
            require_checks=True,
            max_tasks=len(WORK),
            max_inference_requests=24 if repair else 16,
            timeout_seconds=12 if fault == 'review_timeout' else 50,
        )
        cf.write_text(json.dumps(cfg))
        if studio_dir or multica or orca:
            cmd(exe, "multica" if multica else "orca" if orca else "studio", "grant", "demo", "--control")
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            check = ctl("route-check")
            assert check["route_available"] and not server.records
            assert check['routing']['provider_version'] == 'native/8' and check['routing']['classifier'] == 'swarm/task-v3'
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
                    rid = submit_orca(exe, ctl, env, root, allow_blocked=True)
                elif t3:
                    from model_chain_t3 import submit_t3

                    entry = "T3 ACP"
                    rid = submit_t3(exe, ctl, env, root, allow_blocked=True)
                else:
                    entry = "Studio bridge" if studio_dir else "CLI"
                    rid = submit(ctl, env, root, studio_dir)
                if fault in ('review_timeout', 'review_408'):
                    return verify_review_timeout(ctl, cmd, rid, server)
                if fault:
                    return observe_fault(ctl, cmd, rid, check, server)
                if repair:
                    verify_repair(ctl, cmd, root, rid, server.records)
                else:
                    result = verify(ctl, cmd, root, rid, check, entry, server.records)
                    if control:
                        return result
                    print(json.dumps(result), flush=True)
                    if result['status'] != 'PASS':
                        raise SystemExit(1)
        finally:
            server.cancel_gate.set()
            server.shutdown()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path, nargs="?", default=Path("bin/swarmctl"))
    entry = parser.add_mutually_exclusive_group()
    entry.add_argument('--limit-faults', action='store_true', help='Check controller quota and rate limits separately')
    entry.add_argument('--worker-quota', action='store_true', help='Stop parallel Worker tool follow-ups on quota exhaustion')
    entry.add_argument("--gateway-faults", action="store_true", help="Require isolated gateway outages to stop delivery")
    entry.add_argument("--review-timeout", action="store_true", help="Verify review-only recovery after a stalled stream and HTTP 408")
    entry.add_argument("--repair", action="store_true", help="Inject one rejected review and verify incremental repair")
    entry.add_argument("--orca", action="store_true", help="Use Orca MCP with an isolated identity fixture")
    entry.add_argument("--t3", action="store_true", help="Use a temporary T3 host with ACP approval")
    entry.add_argument(
        "--studio-dir", type=Path, help="Run the Swift Studio BridgeTests instead of CLI submission"
    )
    args = parser.parse_args()
    if not __debug__:
        parser.error("Python assertions required")
    if args.review_timeout:
        for fault in ('review_timeout', 'review_408'):
            print(json.dumps(dict(fault=fault, **exercise(args.binary.resolve(strict=True), fault=fault))), flush=True)
        sys.exit(0)
    if args.worker_quota:
        print(json.dumps(exercise(args.binary.resolve(strict=True), fault='worker_quota')))
        sys.exit(0)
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
