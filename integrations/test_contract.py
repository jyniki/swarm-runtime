"""Current protocol, install safety and independent CLI/Studio delivery on synthetic Git only."""

import hashlib
import http.client
import http.server
import json
import os
import re
import socket
import subprocess
import sys
import tempfile
import threading
import time
from contextlib import ExitStack
from pathlib import Path

import route_fixture
from fixture import binary, fixture_env, git_env, worker_overlap_ns
from quickstart import request as demo_request
from studio_demo import TITLE, demo


def snapshot(root):
    return {
        str(p.relative_to(root)): hashlib.sha256(p.read_bytes()).hexdigest()
        if p.is_file()
        else None
        for p in root.rglob("*")
    }


def check_project_registration(exe):
    with tempfile.TemporaryDirectory(prefix='swarm-registration-') as tmp:
        root = Path(tmp).resolve()
        state, repo, alias = root/'state', root/'sample', root/'link'
        repo.mkdir()
        alias.symlink_to(repo, target_is_directory=True)

        def run(*args, home=state, cwd=root, ok=True):
            result = subprocess.run([exe, *args], cwd=cwd, env=fixture_env(root, home, 8741),
                                    capture_output=True, timeout=10)
            assert (result.returncode == 0) == ok, (args[0], result.stderr)
            return result.stdout

        def git(path, *args):
            return subprocess.check_output(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'user.name=demo',
                                            '-c', 'user.email=demo@example.invalid', *args],
                                           env=git_env(), cwd=path, timeout=10).decode().strip()

        for path in (root/'missing', repo):
            run('init', '--project', path, ok=False)
            assert not state.exists(), 'Rejected project created instance state'
        git(repo, 'init', '-q')
        state.mkdir()
        for args in [('--name', 'sample'), ('--project', ''), ('--project', repo),
                     ('--project', repo, '--name', 'bad/name')]:
            run('init', *args, ok=False)
            assert not list(state.iterdir()), 'Rejected registration reserved the empty directory'
        git(repo, 'commit', '--allow-empty', '-qm', 'base')
        run('init', '--project', repo, home=alias/'nested'/'state', ok=False)
        assert not (repo/'nested').exists()
        run('init', '--project', alias, '--name', 'sample')
        project = json.loads(run('project', 'resolve', 'sample'))
        assert project['root'] == str(repo) and project['head'] == git(repo, 'rev-parse', 'HEAD')
        extra = root/'extra'
        extra.mkdir()
        git(extra, 'init', '-q')
        before = snapshot(state)
        run('project', 'add', 'extra', extra, ok=False)
        run('project', 'add', 'implicit', '', cwd=repo, ok=False)
        run('init', '--project', repo, ok=False)
        assert snapshot(state) == before
        git(extra, 'commit', '--allow-empty', '-qm', 'base')
        added = json.loads(run('project', 'add', 'extra', extra))
        assert added == json.loads(run('project', 'resolve', 'extra'))
        assert not git(repo, 'status', '--porcelain') and not git(extra, 'status', '--porcelain')
    print('PASS: invalid project leaves no state, retry with alias succeeds, failed add preserves configuration')


def check_install(exe):
    with tempfile.TemporaryDirectory(prefix="swarm-install-") as tmp:
        root = Path(tmp).resolve()
        for case in (
            "nonempty",
            "version",
            "swarm5",
            "installation",
            "db",
            "evidence",
            "unversioned",
            "pre_artifact",
            "pre_remote_lineage",
            "pre_context",
            "previous",
            "prior_policy",
            "legacy_providers",
            "missing",
            "schema",
            "single",
            "unexpected",
        ):
            d = root / case

            def run(*args, d=d):
                return subprocess.run(
                    [exe, *args],
                    check=False,
                    env=fixture_env(root, d, 8741),
                    cwd=root,
                    timeout=5,
                    capture_output=True,
                )

            if case == "nonempty":
                d.mkdir()
                (d / "sentinel").write_text("existing data")
            else:
                assert run("init").returncode == 0
                if case in ("version", "swarm5", "single", "unexpected", "legacy_providers"):
                    p = d / "config.json"
                    c = json.loads(p.read_text())
                    if case == "legacy_providers":
                        assert c['providers'] == dict.fromkeys(('controller', 'worker', 'controller_model', 'worker_model',
                                                               'controller_protocol', 'worker_protocol'), '')
                        for role in ('controller', 'worker'):
                            c['providers'].pop(role + '_protocol')
                    if case == "swarm5":
                        c["format"] = "swarm/5"
                    if case == "version":
                        c.pop("format")
                    if case == "single":
                        c.pop("worker_adapter")
                    if case == "unexpected":
                        c["extra"] = "unsupported"
                    p.write_text(json.dumps(c))
                elif case == "missing":
                    (d / "state.db").unlink()
                else:
                    # Corrupt copies of fresh synthetic fixtures only. Never open user databases.
                    import sqlite3

                    with sqlite3.connect(d / "state.db") as db:
                        if case == "db":
                            db.execute("PRAGMA user_version=5")
                        if case == "installation":
                            db.execute("UPDATE installation SET format='swarm/5'")
                        if case == "evidence":
                            db.execute("UPDATE installation SET evidence='swarm/5'")
                        if case == "unversioned":
                            db.execute("UPDATE installation SET evidence='swarm/6:native/7'")
                        if case == "pre_remote_lineage":
                            db.execute("UPDATE installation SET evidence='swarm/6:native/7:4.0.0-alpha.7:artifacts/2'")
                        if case == "pre_context":
                            db.execute("UPDATE installation SET evidence='swarm/6:native/7:4.0.0-alpha.7:artifacts/1'")
                        if case == "pre_artifact":
                            db.execute("UPDATE installation SET evidence='swarm/6:native/7:4.0.0-alpha.7'")
                        if case == "previous":
                            db.execute("UPDATE installation SET evidence='swarm/6:native/7:4.0.0-alpha.6'")
                        if case == "prior_policy":
                            db.execute("UPDATE installation SET evidence='swarm/6:native/6:4.0.0-alpha.7:artifacts/3'")
                        if case == "schema":
                            db.execute("DROP TABLE commands")
                    db.close()
            before = snapshot(d)
            assert run("init").returncode != 0
            if case != "nonempty":
                assert run("serve").returncode != 0
            result = run("doctor")
            assert result.returncode != 0 and result.stdout, case
            diagnostic = json.loads(result.stdout)
            assert diagnostic["code"] == ("not_found" if case == "nonempty" else "contract_mismatch"), case
            assert diagnostic["ok"] is False and "routing" not in diagnostic
            assert before == snapshot(d), case
    print(
        "PASS: nonempty init, missing format/state, schema, state and evidence mismatch refused without writes"
    )


def check_diagnostics(exe, *, validate=None):
    with tempfile.TemporaryDirectory(prefix="swarm-doctor-") as tmp, ExitStack() as stack:
        root = Path(tmp).resolve()
        state = root / "state"
        env = fixture_env(root, state, 8741)
        subprocess.run([exe, "init"], cwd=root, env=env, check=True, capture_output=True)
        path = state / "config.json"
        cfg = json.loads(path.read_text())
        upstream = stack.enter_context(route_fixture.Loopback(route_fixture.Provider))
        cfg["providers"] = route_fixture.endpoints(upstream.url)
        env.update(route_fixture.KEYS)
        tools = root / "tools"
        tools.mkdir()
        env["PATH"] = str(tools)
        for name in ["git", "codex", "jcode"]:
            (tools / name).symlink_to("/usr/bin/false")

        def check(command="doctor", code=None):
            path.write_text(json.dumps(cfg))
            before = snapshot(state)
            result = subprocess.run([exe, command], cwd=root, env=env, capture_output=True, timeout=10)
            assert snapshot(state) == before
            assert b"PRIVATE_SENTINEL" not in result.stdout + result.stderr
            assert (result.returncode == 0) == (code is None), (command, code, result.returncode)
            report = json.loads(result.stdout)
            if validate is not None:
                validate(report)
            assert report["ok"] is (code is None) and report.get("code") == code
            assert report["protocol"] == "swarm/6" and report["check"] == command
            assert bool(report.get("error")) == bool(code)
            return report

        report = check()
        assert report["routing"]["provider_version"] == "native/7" and report["routing"]["classifier"] == "swarm/task-v2"
        assert "classifier_configured" not in report["routing"]
        assert [p["stage"] for p in report["route_checks"]] == ["controller", "worker"]
        endpoints = cfg["providers"]
        for role in ('controller', 'worker'):
            cfg['providers'] = {k: v for k, v in endpoints.items() if k != role + '_protocol'}
            check('route-check', 'contract_mismatch')
        cfg["providers"] = dict(endpoints, classifier=upstream.url, classifier_model="demo/rank")
        check("route-check", "contract_mismatch")
        cfg["providers"] = endpoints
        baseline = report["routing"]["policy_fingerprint"]
        cfg['providers'] = dict(endpoints, worker_protocol='responses')
        responses = check('route-check')['routing']
        assert responses['worker']['protocol'] == 'responses' and responses['policy_fingerprint'] != baseline
        cfg['providers'] = dict(endpoints, worker_protocol='messages', worker=upstream.url.removesuffix('/v1') + '/anthropic')
        messages = check('route-check')['routing']
        assert messages['worker']['protocol'] == 'messages' and messages['policy_fingerprint'] != baseline
        cfg['providers'] = endpoints
        assert check("route-check")["routing"]["policy_fingerprint"] == baseline
        for role, key in route_fixture.KEYS.items():
            for value, reason in [("", "missing_key"), ("eyJPRIVATE_SENTINEL.payload.signature", "invalid_key")]:
                env[role] = value
                for command in ("doctor", "route-check"):
                    denied = check(command, "unavailable")
                    assert not denied["route_available"] and not denied["routing"].get("policy_fingerprint")
                    assert [(p["stage"], p["code"]) for p in denied["route_checks"] if p["code"] != "ok"] == [
                        (role.split("_")[1].lower(), reason)]
                assert not upstream.records
            env[role] = key
        (tools / "jcode").unlink()
        (root / "jcode").symlink_to("/usr/bin/false")
        env["PATH"] += os.pathsep + "."
        missing = check(code="unavailable")
        assert missing["route_available"] and not next(c for c in missing["checks"] if c["name"] == "jcode")["available"]
        assert check("route-check")["route_available"]
        (tools / "jcode").symlink_to("/usr/bin/false")
        cfg["workspace"] = "layerfs"
        check(code="unavailable")
        cfg["workspace"] = "git"
        cfg["nodes"] = {"demo": {"host": "demo", "binary": "/bin/swarmctl", "slots": 1}}
        remote = check(code="unavailable")
        assert remote["route_available"] and next(c for c in remote["checks"] if c["name"] == "ssh")["required"]
        assert check("route-check")["route_available"]
        cfg["nodes"] = {}
        assert not upstream.records
        cfg["PRIVATE_SENTINEL"] = True
        check("route-check", "contract_mismatch")
        print("PASS: CLI diagnostics, strict install, tool discovery and native credentials without dispatch")


def check_coordinator(exe):
    with tempfile.TemporaryDirectory(prefix="swarm-coordinator-") as tmp:
        root = Path(tmp).resolve()
        state = root / "state"
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            env = fixture_env(root, state, sock.getsockname()[1])

        def run(*args, check=True):
            return subprocess.run(
                [exe, *args], cwd=root, env=env, capture_output=True, timeout=5, check=check
            )

        run("init")
        checkpoint = state / "coordinator.json"
        instance = json.loads(checkpoint.read_bytes())["instance"]

        def boot(owner, generation):
            proc = subprocess.Popen([exe, "serve", owner, str(generation)], cwd=root, env=env)
            try:
                for _ in range(100):
                    assert proc.poll() is None
                    reply = run("health", check=False)
                    if reply.returncode == 0:
                        break
                    time.sleep(0.05)
                else:
                    raise TimeoutError("coordinator did not start")
                health = json.loads(reply.stdout)
                assert health["instance"] == instance
                identity = health["coordinator"]
                assert identity["owner"] == owner and identity["generation"] == generation
                assert re.fullmatch(r"[0-9a-f]{24}", identity["boot_id"])
                # Only test state is touched. Health must never advertise a future
                # owner from disk while the current process holds the service lock.
                original = checkpoint.read_bytes()
                try:
                    future = dict(json.loads(original), owner="future", generation=generation + 1)
                    checkpoint.write_text(json.dumps(future))
                    assert json.loads(run("health").stdout)["coordinator"] == identity
                finally:
                    checkpoint.write_bytes(original)
                return identity["boot_id"]
            finally:
                proc.terminate()
                proc.wait(timeout=10)

        first = boot("local", 1)
        restarted = boot("local", 1)
        run("coordinator", "transfer", "local", "1", "standby")
        stale = run("serve", "local", "1", check=False)
        assert stale.returncode != 0 and b"stale coordinator" in stale.stderr
        transferred = boot("standby", 2)
        assert len({first, restarted, transferred}) == 3
    print("PASS: locked boot identity, same-generation restart, handoff and stale launch refusal")


def check_client(exe, control):
    def configure(state, repo, run):
        root = state.parent
        other = root / "other"
        run("git", "clone", "--quiet", "--no-local", repo, other)
        folder = root / "links"
        folder.mkdir()
        (folder / "viewer").symlink_to(other)
        config = state / "config.json"
        cfg = json.loads(config.read_text())
        cfg["roots"] = [str(folder)]
        config.write_text(json.dumps(cfg))
        found = json.loads(run(exe, "project", "discover").stdout)
        assert [(r["project"], r["registered"]) for r in found] == [
            ("demo", True),
            ("viewer", False),
        ]
        d = state / "studio.json"
        saved = d.read_bytes()
        d.chmod(0o644)
        assert run(exe, "studio", "grant", "viewer", check=False).returncode != 0
        d.chmod(0o600)
        run(exe, "studio", "grant", "viewer")
        assert (
            run(exe, "studio", "grant", "viewer", "--control", check=False).returncode
            != 0
        )
        run(exe, "multica", "grant", "demo", "--control")
        assert d.read_bytes() == saved

    with demo(exe, control, configure=configure) as (state, repo, run):
        settings = json.loads((state / "studio.json").read_text())
        addr = settings["address"]
        headers = {
            "Authorization": "Bearer " + settings["token"],
            "X-Swarm-Protocol": settings["protocol"],
            "X-Swarm-Instance": settings["instance"],
            "Content-Type": "application/json",
        }

        def api(path, body=None, key=None, expect=200, extra=None):
            conn = http.client.HTTPConnection(addr, timeout=15)
            try:
                h = dict(headers)
                if key:
                    h["Idempotency-Key"] = key
                h.update(extra or {})
                conn.request(
                    "GET" if body is None else "POST",
                    "/v1/" + path,
                    json.dumps(body) if body is not None else None,
                    h,
                )
                res = conn.getresponse()
                data = res.read()
                assert res.status == expect, (path, res.status, data[:120])
                value = json.loads(data)
                if expect >= 400:
                    assert set(value) == {"code", "error"} and value["error"], (path, value)
                    assert b"PRIVATE_SENTINEL" not in data
                    if expect != 409:
                        assert value["code"] == {400: "bad_request", 401: "unauthorized",
                            403: "authorization_denied", 404: "unknown_receipt"}[expect]
                return value
            finally:
                conn.close()

        health = api("health")
        coordinator = health["coordinator"]
        assert set(coordinator) == {"owner", "generation", "boot_id"}
        assert coordinator == json.loads(run(exe, "health").stdout)["coordinator"]
        assert health["adapters"] == dict(commander="codex", worker="jcode", provider="native")
        assert health["routing_policy"] == dict(
            controller=dict(agent="codex", provider="unknown", model="unknown", protocol="unknown"),
            worker=dict(agent="jcode", provider="unknown", model="unknown", protocol="unknown"),
            policy_version="native/7", classifier="swarm/task-v2", effort="auto")
        caps = health["capabilities"]
        assert {"turns", "node_probe", "repair_evidence_v3"}.issubset(caps) and settings["protocol"] == "swarm/6"
        assert ("submit" in caps) == control
        if control:
            assert "context" in caps
        projects = api("projects")
        base = projects[0]["base"]
        assert api("runs") == []
        assert [(r["id"], r["control"]) for r in projects] == [
            ("demo", control),
            ("viewer", False),
        ]
        api(
            "runs",
            {"project": "viewer", "goal": TITLE, "base": projects[1]["base"]},
            "readonly-project",
            403,
        )
        link = state.parent / "links/viewer"
        link.unlink()
        link.symlink_to(repo)
        assert api("projects") == projects[:1]
        q = {
            "project": "demo",
            "goal": TITLE,
            "base": base,
            "context": json.dumps(
                {
                    "text": "scope",
                    "attachments": [{"name": "说明 文档.txt", "text": "synthetic"}],
                }
            ),
            "policy": {"autonomy": "L3"},
        }
        assert api("runs", q, "wrong-instance", 409, {"X-Swarm-Instance": "missing"})["code"] == "instance_mismatch"
        assert api("runs", q, "wrong-both", 409, {"X-Swarm-Instance": "missing",
            "X-Swarm-Protocol": "PRIVATE_SENTINEL"})["code"] == "contract_mismatch"
        api("inbox?offset=-1", expect=400)
        api("runs", q, "swarm5", 409, {"X-Swarm-Protocol": "swarm/5"})
        api("runs", q, "swarm2", 409, {"X-Swarm-Protocol": "swarm/2"})
        api("runs", q, "wrong-contract", 409, {"X-Swarm-Protocol": "swarm/1"})
        api("runs", q, "browser", 401, {"Origin": "https://example.invalid"})
        for change in (
            {"project": "viewer"},
            {
                "context": json.dumps(
                    {"attachments": [{"name": "../evil.txt", "text": "no"}]}
                )
            },
            {"project": "secret"},
            {"base": "a" * 40},
            {"commander": "manual"},
            {"checks": ["verify"]},
            {"mode": "remote"},
        ):
            api("runs", {**q, **change}, "denied", 403)
        assert api("runs") == []
        if not control:
            api("runs", q, "readonly", 403)
            assert api("runs") == []
            print("PASS: scoped read-only, identity, origin and dispatch refusal")
            return
        created = api("runs", q, "studio-case")
        rid = created["id"]
        assert created["receipt"]["applied_revision"] == 1
        assert created["receipt"]["operation_id"] == "studio-case"
        other = json.loads((state / "multica.json").read_text())
        other_auth = {"Authorization": "Bearer " + other["token"]}
        assert api("runs", extra=other_auth) == []
        api("runs/" + rid, expect=403, extra=other_auth)
        api("receipts/studio-case", expect=404, extra=other_auth)
        assert api("receipts/studio-case")["receipt"] == created["receipt"]
        page = api("runs/" + rid + "/turns")
        assert page["items"][0]["id"] == created["receipt"]["turn_id"]
        assert "synthetic" not in json.dumps(page) and "scoped:" not in json.dumps(page)
        assert api("runs", q, "studio-case")["id"] == rid
        assert api("runs", {**q, "acceptance": "different"}, "studio-case", 409)["code"] == "conflict"

        def cli(*args):
            return json.loads(run(exe, *args).stdout)

        row = cli("wait", rid, "20")
        assert row["state"] == "ready" and row["goal"]["verified"]
        path = "runs/" + rid
        view = api(path)
        assert (
            "path" not in view
            and "origin" not in view
            and "accept" in view["allowed_actions"]
        )
        assert len(api("runs")) == 1 and len(view["attempts"]) == 3
        workers = [
            a
            for a in view["attempts"]
            if a["kind"] == "worker" and a["status"] == "done"
        ]
        worker_overlap_ns(workers)
        rev = view["revision"]
        api(path + "/events?after=invalid", expect=400)
        api(path + "/turns?after=invalid", expect=400)
        assert api(path + "/delivery?revision=0", expect=409)["code"] == "stale_revision"
        result = api(path + "/delivery?revision=" + str(rev))
        assert result["hash"] == view["goal"]["delivery_hash"]
        assert sorted(f["path"] for f in result["files"]) == [
            "intervals.py",
            "serialize.py",
        ]
        approve = {
            "op": "accept",
            "epoch": view["epoch"],
            "revision": rev,
            "value": result["hash"],
        }
        api(path + "/commands", {**approve, "value": "wrong"}, "bad-hash", 409)
        stale = api(path + "/commands", {**approve, "revision": rev + 1}, "wrong-revision", 409)
        assert stale["code"] == "stale_revision"
        assert api(path + "/commands", approve, "approve")["goal"]["accepted"]
        assert api(path + "/commands", approve, "approve")["goal"]["accepted"]
        assert not run("git", "status", "--porcelain").stdout
        (Path(result["worktree"]) / "intervals.py").write_text("changed")
        assert api(path + "/delivery?revision=" + str(rev), expect=409)["code"] == "delivery_not_verified"
        run(
            "git",
            "-c",
            "user.name=Demo",
            "-c",
            "user.email=demo@example.invalid",
            "commit",
            "--allow-empty",
            "-qm",
            "new base",
        )
        assert api("projects") == [] and api("runs") == []
        api(path, expect=403)
        api(path + "/events", expect=403)
        api(path + "/turns", expect=403)
        api("receipts/studio-case", expect=403)
        print(
            "PASS: scoped synthetic delivery 1/2/1, receipt replay, conflicting intent, stale hash and changed worktree"
        )


def check_acp_demo(exe):
    with tempfile.TemporaryDirectory(prefix='swarm-acp-') as tmp:
        root = Path(tmp).resolve()
        script = Path(__file__).resolve().with_name('acp_demo.py')
        env = dict(git_env(), HOME=tmp, SWARM_HOME=str(root/'existing'), TMPDIR=tmp)
        subprocess.run(['git', 'init', '-q'], cwd=root, env=env, check=True)
        env.update(GIT_DIR=str(root/'.git'), GIT_WORK_TREE=tmp, GIT_INDEX_FILE=str(root/'outer-index'))
        before = snapshot(root)
        result = json.loads(subprocess.check_output([sys.executable, '-B', script, '--bin', exe],
                                                    cwd=root, env=env, timeout=45))
        assert result['provider'] == 'acp' and result['models'] == 'synthetic'
        assert result['counts'] == [1, 1, 1] and result['state'] == 'awaiting_review'
        assert result['restored'] is True and result['source_clean'] is True
        assert snapshot(root) == before
        print('PASS: standalone ACP Demo, restored session and unchanged caller Git state')


def check_quickstart(exe, script):
    with tempfile.TemporaryDirectory(prefix='swarm-quickstart-') as tmp:
        root = Path(tmp).resolve()
        out = root / '交付 my result'
        env = dict(git_env(), HOME=tmp, SWARM_HOME=str(root / 'existing'))
        subprocess.run(['git', 'init', '-q'], cwd=root, env=env, check=True)
        env.update(GIT_DIR=str(root / '.git'), GIT_WORK_TREE=tmp, GIT_INDEX_FILE=str(root / 'outer-index'), TMPDIR=tmp)
        command = [sys.executable, '-B', script, '--bin', exe, '--output', out]
        result = json.loads(subprocess.check_output(command, cwd=root, env=env, text=True))
        assert result['models'] == 'synthetic' and result['counts'] == [1, 2, 1]
        assert set(snapshot(out)) == {'delivery.patch', 'evidence.json', 'verify.py'}
        report = json.loads((out / 'evidence.json').read_text())
        assert report['schema'] == 'swarm/6' and report['run_id'] == result['run_id']
        assert report['configured_checks_passed'] and not report.get('calls')
        assert report['delivery_hash'] == hashlib.sha256((out / 'delivery.patch').read_bytes()).hexdigest()
        before = snapshot(out)
        retry = subprocess.run(command, cwd=root, env=env, capture_output=True)
        assert retry.returncode != 0 and snapshot(out) == before and not (root / 'existing').exists()
        verify = [sys.executable, '-B', script, '--verify', out]
        original = snapshot(root)
        for _ in range(2):
            assert subprocess.check_output(verify, cwd=root, env=env, timeout=15).strip() == b'3 checks passed'
            assert snapshot(root) == original

        def reject():
            before = snapshot(root)
            failed = subprocess.run(verify, cwd=root, env=env, capture_output=True, timeout=15)
            assert failed.returncode != 0 and b'Traceback' not in failed.stderr and not failed.stdout
            assert snapshot(root) == before

        evidence = out / 'evidence.json'
        original_report = evidence.read_bytes()
        for change in [dict(schema='swarm/5'), dict(calls=None), dict(configured_checks_passed=1),
                       dict(goal_revision=True), dict(revision=2), dict(state='waiting'), dict(goal_id=''),
                       dict(base='missing'), dict(delivery_hash='0'*64), dict(unexpected=True)]:
            evidence.write_text(json.dumps({**report, **change}))
            reject()
        evidence.write_bytes(b'{"calls":[{}],'+original_report[1:])
        reject()
        evidence.write_bytes(original_report)
        checker = out / 'verify.py'
        original_check = checker.read_bytes()
        checker.write_text("print('3 checks passed')")
        reject()
        checker.write_bytes(original_check)
        patch = out / 'delivery.patch'
        changed = patch.read_bytes().replace(b'+    return result', b'+    return list(result)')
        patch.write_bytes(changed)
        evidence.write_text(json.dumps({**report, 'delivery_hash': hashlib.sha256(changed).hexdigest()}))
        reject()
        print('PASS: CLI quickstart, nested Git isolation, repeatable offline replay and altered evidence rejection')


def check_wait_failures(exe, state, health):
    requests = []

    class Snapshot(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            requests.append(self.path)
            self.send_response(200)
            self.end_headers()
            self.wfile.write(json.dumps(health if self.path == '/v1/health' else snapshot).encode())

        def log_message(self, *args):
            pass

    with http.server.HTTPServer(('127.0.0.1', 0), Snapshot) as server:
        env = fixture_env(state.parent, state, server.server_port)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            for failure in ('gateway_unavailable', 'quota_exhausted', 'rate_limited', None):
                requests.clear()
                snapshot = dict(id='demo', event_cursor=17, state='cancelled', reason='cancelled')
                if failure:
                    snapshot.update(state='blocked', reason='plan failed', blocking_attempt='plan1', model_failure=failure)
                result = subprocess.run([exe, 'wait', 'demo', '2'], env=env, capture_output=True, timeout=5)
                assert result.returncode != 0 and snapshot['state'] + ':' in result.stderr.decode(), result.stderr
                assert json.loads(result.stdout) == snapshot, failure
                assert requests == ['/v1/health', '/v1/runs/demo'], requests
        finally:
            server.shutdown()
            thread.join()
    print('PASS: wait preserves blocked and cancelled snapshots from one read')


def check_cli(exe):
    with demo(exe) as (state, _repo, run):
        req = demo_request("L2")
        file = state / "request.json"
        file.write_text(json.dumps(req))

        def cli(*args):
            return json.loads(run(exe, *args).stdout)

        check_wait_failures(exe, state, cli('health'))
        rid = cli("submit", file, "--key", "cli-demo")["id"]
        created = cli("receipt", "cli-demo")
        assert created["run_id"] == rid and created["turn_id"] == cli("turns", rid)["items"][0]["id"]
        wait = cli("wait", rid, "20")
        assert wait["state"] == "waiting", wait["state"]
        assert wait == cli('inspect', rid) and wait['event_cursor'] > 0
        assert len(wait["attempts"]) == 2
        cli(
            "decide",
            rid,
            wait["goal"]["decisions"][0]["id"],
            "approve",
            "--key",
            "approve",
        )
        row = cli("wait", rid, "20")
        assert row["goal"]["verified"] and not row["goal"]["accepted"]
        assert row == cli('inspect', rid) and row['event_cursor'] > wait['event_cursor']
        assert len(row["attempts"]) == 3 and row["state"] == "ready"
        assert (
            cli("submit", file, "--key", "cli-demo")["id"] == rid
            and len(cli("list")) == 1
        )
        assert not run("git", "status", "--porcelain").stdout
        print(
            "PASS: standalone CLI L2, decision, verified synthetic 1/2/1 delivery, no implicit human acceptance"
        )


if __name__ == "__main__":
    exe = binary(sys.argv[1] if len(sys.argv) > 1 else None)
    check_project_registration(exe)
    check_install(exe)
    check_diagnostics(exe)
    check_coordinator(exe)
    check_cli(exe)
    check_quickstart(exe, Path(__file__).resolve().with_name('quickstart.py'))
    check_acp_demo(exe)
    check_client(exe, False)
    check_client(exe, True)
