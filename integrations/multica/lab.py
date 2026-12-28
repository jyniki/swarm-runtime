#!/usr/bin/env python3
"""Isolated Multica acceptance. The default runs a fixed check without other workbenches."""

import argparse
import contextlib, os, tempfile, subprocess, shutil, sys, socket, time, json, secrets, uuid, urllib.request, urllib.error, signal, re
from pathlib import Path

B = Path(__file__).resolve().parent
S = B.parents[1]
sys.path.insert(0, str(B.parent))
from fixture import binary, git_env
from live import ProviderConfigError, add_provider_options, preflight, provider_options
from orca.install_demo import check_contract, write_bridge

parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
parser.add_argument('source', type=Path, help='Clean Multica v0.16.1 source checkout')
mode = parser.add_mutually_exclusive_group()
mode.add_argument('--interop', action='store_true', help='Also test T3 Code, the Orca MCP bridge and cross-origin cancellation')
mode.add_argument('--goal', action='store_true', help='Test a Goal using the synthetic upstream')
mode.add_argument('--cancel-goal', action='store_true', help='Test member cancellation of a synthetic Goal')
mode.add_argument('--preflight', action='store_true', help='Check Multica and provider inputs offline without starting the lab')
mode.add_argument('--live-goal', type=Path, metavar='NEW_DIR', help='Use real models after the gateway checks')
add_provider_options(parser)
options = parser.parse_args()
if not __debug__:
    parser.error('assertions required')
if (options.providers or options.expect_policy or options.controller_key_env or options.worker_key_env) and not (options.live_goal or options.preflight):
    parser.error('use provider options only with --preflight or --live-goal')
provider_file, expected_policy, sources = provider_options(parser, options, execute=options.live_goal is not None)
live_output = options.live_goal.resolve() if options.live_goal else None
cancel_lab = options.cancel_goal
goal_lab = cancel_lab or options.goal or live_output is not None
t3 = shutil.which('t3') if options.interop else None
if options.interop and not t3:
    parser.error('Install T3 Code or omit --interop for the standalone Multica check')
if goal_lab:
    missing = [name for name in ('codex', 'jcode') if not shutil.which(name)]
    if missing:
        parser.error('Missing Goal tools: ' + ', '.join(missing) + '; omit the Goal option for the fixed check')
mcroot = options.source.resolve()
if (
    subprocess.check_output(
        ["git", "-C", mcroot, "rev-parse", "HEAD"], text=True, env=git_env()
    ).strip()
    != "c0409c2666eeb36b8f8cad3ff52a5b09aa55f31b"
):
    raise SystemExit("Unexpected Multica source version")
if subprocess.check_output(
    ["git", "-C", mcroot, "status", "--porcelain"], text=True, env=git_env()
).strip():
    raise SystemExit("Use a clean temporary clone")
G = Path(os.environ.get("PG_BIN", "/opt/homebrew/opt/postgresql@17/bin"))
C = binary(os.environ.get("SWARM_TEST_BIN"))
M = shutil.which("multica")
if not M or not shutil.which('go'):
    parser.error('Install Multica CLI 0.16.1 and Go before starting the isolated workspace')
if not G.is_absolute() or not all(os.access(G / tool, os.X_OK) for tool in ('initdb', 'pg_ctl')):
    parser.error('Set PG_BIN to the absolute PostgreSQL 17 bin directory containing initdb and pg_ctl')
pin = None
if options.preflight or live_output:
    pin = preflight(C, 'multica', None, False, provider_file=provider_file,
                    expected_policy=expected_policy, key_sources=sources)
    print(json.dumps(pin, indent=2), flush=True)
    if not pin['ready']:
        raise SystemExit(1)
    if options.preflight:
        raise SystemExit(0)
    if live_output.exists():
        parser.error('--live-goal requires a new output directory')
os.umask(0o077)


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return str(s.getsockname()[1])


def say(*args):
    print(*args, flush=True)


with (
    tempfile.TemporaryDirectory(prefix="mclab-", dir="/tmp") as tmp,
    contextlib.ExitStack() as stack,
):
    d = Path(tmp)
    pg = d / "db"
    pgport = port()
    apiport = port()
    url = "http://127.0.0.1:" + apiport
    bin = d / "bin"
    bin.mkdir()
    env = dict(
        HOME=tmp,
        PATH=str(bin) + ":/usr/bin:/bin:/usr/sbin:/sbin",
        TMPDIR=tmp,
        LANG="en_US.UTF-8",
        NO_PROXY="localhost,127.0.0.1",
        HTTP_PROXY="http://127.0.0.1:1",
        HTTPS_PROXY="http://127.0.0.1:1",
        DO_NOT_TRACK="1",
        XDG_CONFIG_HOME=tmp + "/cfg",
        APP_ENV="test",
        GIT_CONFIG_GLOBAL="/dev/null",
        GIT_CONFIG_NOSYSTEM="1",
    )
    # Use a build overlay solely to keep the private HTTP server on loopback.
    main = mcroot / "server/cmd/server/main.go"
    body = main.read_text()
    orig = 'newMainHTTPServer(":"+port, r)'
    if body.count(orig) != 1:
        raise RuntimeError("unexpected HTTP listener")
    target = d / "main.go"
    target.write_text(body.replace(orig, 'newMainHTTPServer("127.0.0.1:"+port, r)'))
    overlay = d / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(main): str(target)}}))
    for name, cmd in [("mc-local", "server"), ("mc-migrate", "migrate")]:
        subprocess.run(
            ["go", "build", "-overlay=" + str(overlay), "-o", d / name, "./cmd/" + cmd],
            cwd=mcroot / "server",
            env=git_env(live=True),
            check=True,
            timeout=240,
        )

    def run(*cmd, ev=None, ok=True, cwd=d, stdin=None, timeout=25):
        r = subprocess.run(
            cmd,
            env=ev or env,
            cwd=cwd,
            text=True,
            capture_output=True,
            input=stdin,
            timeout=timeout,
        )
        if r.returncode and ok:
            raise RuntimeError(
                (
                    Path(cmd[0]).name,
                    cmd[1:3],
                    r.returncode,
                    re.sub("[a-zA-Z0-9_.-]{40,}", "<redacted>", r.stderr[-380:]),
                )
            )
        return r.stdout

    def stop(p):
        if p.poll() is None:
            os.killpg(p.pid, signal.SIGTERM)
            try:
                p.wait(timeout=7)
            except subprocess.TimeoutExpired:
                os.killpg(p.pid, signal.SIGKILL)
                p.wait()

    def start(name, *cmd, ev=None):
        log = stack.enter_context((d / name).open("w"))
        p = subprocess.Popen(
            cmd,
            env=ev or env,
            stdout=log,
            stderr=log,
            stdin=subprocess.DEVNULL,
            cwd=d,
            start_new_session=True,
        )
        stack.callback(stop, p)
        return p

    def waitport(p, n):
        for _ in range(100):
            if p.poll() is not None:
                raise RuntimeError("startup failure")
            try:
                with socket.create_connection(("127.0.0.1", int(n)), 0.15):
                    return
            except OSError:
                time.sleep(0.1)
        raise RuntimeError("startup timeout")

    def api(path, obj):
        req = urllib.request.Request(
            url + path,
            data=json.dumps(obj).encode(),
            headers={"Content-Type": "application/json"},
        )
        try:
            return json.load(urllib.request.urlopen(req, timeout=6))
        except urllib.error.HTTPError as e:
            raise RuntimeError((e.code, e.read()[:130]))

    def mc(*args):
        return json.loads(run(M, *args, "--output", "json", ev=client))

    run(
        G / "initdb",
        "-D",
        pg,
        "-U",
        "demo",
        "--locale=C",
        "-E",
        "UTF8",
        "--auth-local=trust",
        "--auth-host=reject",
        "--no-sync",
    )
    run(
        G / "pg_ctl",
        "-D",
        pg,
        "-l",
        d / "pg.log",
        "-o",
        f"-p {pgport} -h '' -k {d}",
        "-w",
        "start",
    )
    stack.callback(run, G / "pg_ctl", "-D", pg, "-m", "fast", "-w", "stop")

    serverenv = dict(
        env,
        PORT=apiport,
        JWT_SECRET=secrets.token_hex(32),
        DATABASE_URL=f"postgres://demo@/postgres?host={d}&port={pgport}&sslmode=disable",
        FRONTEND_ORIGIN=url,
        ALLOW_SIGNUP="true",
        LOCAL_UPLOAD_DIR=str(d / "uploads"),
    )
    os.symlink(mcroot / "server/migrations", d / "migrations")
    run(d / "mc-migrate", "up", ev=serverenv, timeout=50)
    say("database migrated")
    server = start("api.log", d / "mc-local", ev=serverenv)
    waitport(server, apiport)
    user = "pilot@example.invalid"
    api("/auth/send-code", {"email": user})
    otp = re.search(
        "Verification code for pilot@example.invalid: ([0-9]+)",
        (d / "api.log").read_text(),
    ).group(1)
    tok = api("/auth/verify-code", {"email": user, "code": otp})["token"]
    client = dict(env, MULTICA_SERVER_URL=url, MULTICA_TOKEN=tok)
    w = mc(
        "workspace",
        "create",
        "--name",
        "Swarm Sandbox",
        "--slug",
        "swarm-sandbox",
        "--issue-prefix",
        "SWD",
    )
    say("isolated workspace created")
    wid = w["id"]
    client["MULTICA_WORKSPACE_ID"] = wid
    # The Multica daemon requires its own ephemeral login file. Neither
    # confirm_cancel nor the task Profile may use it as a credential fallback.
    # Multica checks for a live daemon by profile, even across separate HOME
    # directories. Never share a health identity with the user's default daemon.
    lab_profile = "swlab-" + secrets.token_hex(8)
    login_dir = d / ".multica" / "profiles" / lab_profile
    login_dir.mkdir(parents=True)
    (login_dir / "config.json").write_text(
        json.dumps(dict(server_url=url, workspace_id=wid, token=tok))
    )
    proj = mc("project", "create", "--title", "Demo")
    pid = proj["id"]
    say("synthetic project created")
    if not goal_lab:
        ctl = C
        swport = port()
        senv = dict(env, SWARM_HOME=str(d / "state"), SWARM_ADDR="127.0.0.1:" + swport)
        repo = d / "demo"
        repo.mkdir(mode=0o700)
        for name in ('intervals.py', 'verify.py'):
            shutil.copyfile(S / 'examples/swarm-demo/app' / name, repo / name)

        def ctlrun(*args):
            return run(ctl, *args, ev=senv, cwd=repo)

        for args in [
            ("init", "-q"),
            ("add", "intervals.py", "verify.py"),
            (
                "-c",
                "user.name=Fixture",
                "-c",
                "user.email=test@example.invalid",
                "-c",
                "core.hooksPath=/dev/null",
                "commit",
                "-qm",
                "synthetic",
            ),
        ]:
            run("git", *args, cwd=repo)
        ctlrun("init", "--project", repo)
        cf = d / "state/config.json"
        cfg = json.loads(cf.read_text())
        # An isolated sentinel makes the cancellation window deterministic.
        gate=d/'slow'
        action = [sys.executable, "-B", "-c", """
import time, sys, runpy, pathlib
gate = pathlib.Path(sys.argv[1])
for _ in range(400):
    if not gate.exists():
        break
    time.sleep(0.05)
runpy.run_path('verify.py')
""", str(gate)]
        verify = {"verify": [sys.executable, "-B", "verify.py"]}
        cfg.update(
            roots=[],
            demo_sessions=True,
            actions={"verify":action},
            checks=verify,
            workspace="git",
            worktrees=str(d / "trees"),
            require_checks=True,
        )
        cf.write_text(json.dumps(cfg))
        if options.interop:
            (d/'swarmctl').symlink_to(ctl)
            orca = write_bridge(d, check_contract(ctl, repo, senv, cfg))
        sp = start("swarm.log", ctl, "serve", ev=senv)
        waitport(sp, swport)
        (d / "adapter.json").write_text(
            json.dumps(
                dict(
                    ctl=str(ctl), workspace=wid, home=str(d / "state"), addr=senv["SWARM_ADDR"]
                )
            )
        )
    ad = bin / "swarm-multica-demo"
    ad.write_text(
        "#!"
        + sys.executable
        + """
import os
from pathlib import Path
if os.getenv("MULTICA_TASK_ID"):
    (Path(__file__).parent.parent / (os.environ["MULTICA_TASK_ID"] + ".pid")).write_text(str(os.getpid()))
"""
        + (S / "integrations/multica/profile.py").read_text()
    )
    ad.chmod(0o700)
    did = str(uuid.uuid4())
    client["MULTICA_DAEMON_ID"] = did
    agentd = start(
        "daemon.log",
        M,
        "--profile",
        lab_profile,
        "daemon",
        "start",
        "--foreground",
        "--no-auto-update",
        "--no-auto-reload",
        "--daemon-id",
        did,
        "--workspaces-root",
        str(d / "tasks"),
        "--poll-interval",
        "1s",
        "--heartbeat-interval",
        "2s",
        ev=client,
    )
    # A busy host can take more than two seconds to register this daemon.
    # Retry only the explicit pre-insert refusal from Multica 0.16.1.
    deadline = time.monotonic() + 15
    while True:
        if agentd.poll() is not None:
            raise RuntimeError("Multica daemon exited before registration")
        try:
            prof = mc(
                "runtime", "profile", "create", "--display-name", "Swarm Demo",
                "--command-name", "swarm-multica-demo", "--runtime-type", "opencode",
                "--daemon-id", did,
            )
            break
        except RuntimeError as err:
            if ("daemon_id must select a registered local machine" not in str(err)
                    or time.monotonic() >= deadline):
                raise
            time.sleep(.35)
    say("custom profile created")
    for i in range(12):
        runtimes = mc("runtime", "list")
        rt = next(
            (
                x
                for x in runtimes
                if x.get("runtime_profile_id") == prof["id"]
                or x.get("profile_id") == prof["id"]
            ),
            None,
        )
        if rt:
            break
        time.sleep(0.5)
    if rt is None:
        raise RuntimeError(
            ("runtime missing", len(runtimes), list(runtimes[0]) if runtimes else [])
        )
    say("runtime detected")
    agent = mc("agent", "create", "--name", "Swarm Demo", "--runtime-id", rt["id"])
    aid = agent["id"]
    say("agent ready")
    if goal_lab:
        from goal_probe import exercise_multica
        try:
            exercise_multica(C, d, mc, M, url, wid, pid, aid, live_output, cancel_member=tok if cancel_lab else None,
                             pin=pin, provider_file=provider_file)
        except ProviderConfigError as exc:
            raise SystemExit(str(exc)) from None
        raise SystemExit(0)
    (d / "adapter.json").write_text(
        json.dumps(
            dict(
                ctl=str(ctl),
                workspace=wid,
                home=str(d / "state"),
                addr=senv["SWARM_ADDR"],
                multica=M,
                server=url,
                agent=aid,
                project=pid,
                write_receipts=True,
                cancel_receipts=True,
            )
        )
    )

    def receipt(issue, run_id, original_task):
        comments = mc("issue", "comment", "list", issue, "--full")
        posted = [
            c for c in comments if c["content"].startswith("[swarm-demo:v1]")
        ]
        assert len(posted) == 1, ("unexpected receipt count", len(posted))
        row = posted[0]
        assert row["issue_id"] == issue and row["source_task_id"] == original_task
        assert row["author_type"] == "agent" and row["author_id"] == aid
        revision = json.loads(ctlrun("inspect", run_id))["revision"]
        assert row["content"] == (
            f"[swarm-demo:v1] run={run_id} revision={revision} "
            "verified=true state=awaiting_review"
        )
        return row["id"]

    issue = mc(
        "issue",
        "create",
        "--title",
        "SWARM_DEMO_CHECK",
        "--project",
        pid,
        "--assignee-id",
        aid,
        "--status",
        "todo",
    )
    iid = issue["id"]
    say("issue created")
    for i in range(35):
        runs = mc("issue", "runs", iid)
        rs = json.loads(ctlrun("list"))
        if runs and i % 5 == 0:
            say("multica run", runs[0].get("status"), len(rs))
        if runs and runs[0].get("status") in [
            "completed",
            "failed",
            "cancelled",
            "succeeded",
        ]:
            break
        time.sleep(0.5)
    say(
        "results",
        [(x.get("status"), str(x.get("error", ""))[:120]) for x in runs],
        len(rs),
    )

    if not rs:
        raise RuntimeError("Swarm not reached")
    assert len(rs) == 1 and rs[0]["state"] == "awaiting_review"
    assert runs[0]["status"] == "completed" and rs[0]["id"] in str(runs[0]["result"]), (
        "Missing Swarm receipt in Multica result"
    )
    first = runs[0]["id"]
    rid = rs[0]["id"]
    original = json.loads(ctlrun('inspect', rid))
    assert original['request']['source'] == 'multica'
    attempts = original['attempts']
    assert [(a['kind'], a['status']) for a in attempts] == [('worker', 'done'), ('integration', 'done')]
    first_receipt = receipt(iid, rs[0]["id"], first)
    dup = mc("issue", "rerun-task", first, "--fresh")
    say("rerun requested")
    for _ in range(30):
        rows = mc("issue", "runs", iid)
        done = [u for u in rows if u["id"] != first and u["status"] == "completed"]
        if done:
            break
        time.sleep(0.5)
    assert done and rs[0]["id"] in str(done[0]["result"])
    assert len(json.loads(ctlrun("list"))) == 1
    assert receipt(iid, rs[0]["id"], first) == first_receipt
    assert len(rows) == 2
    say("PASS: one native agent receipt across two Multica tasks, no self-dispatch")
    say("PASS: real local Multica profile, assigned issue + fresh rerun; same Swarm ID")

    # A mention can schedule a new host task. It must not be interpreted as
    # permission to dispatch again, even when the text resembles a command.
    trigger = mc(
        "issue", "comment", "add", iid, "--content",
        f"[@Swarm Demo](mention://agent/{aid}) SWARM_DEMO_CHECK",
    )
    for _ in range(50):
        rows = mc("issue", "runs", iid)
        matched = [x for x in rows if x.get("trigger_comment_id") == trigger["id"]]
        if matched and matched[0]["status"] in ("completed", "failed"):
            break
        time.sleep(0.25)
    assert len(matched) == 1 and matched[0]["status"] == "completed"
    assert "SWARM_IGNORED" in str(matched[0]["result"])
    assert receipt(iid, rid, first) == first_receipt
    assert len(rows) == 3 and len({row['id'] for row in rows}) == 3
    current, = json.loads(ctlrun('list'))
    assert current['id'] == rid and current['state'] == 'awaiting_review'
    assert json.loads(ctlrun('inspect', rid))['attempts'] == attempts
    assert not run('git', 'status', '--porcelain', cwd=repo)
    say("PASS: synthetic mention scheduled a host task only, no Swarm dispatch or new receipt")
    if not options.interop:
        say(json.dumps(dict(provider='multica', models='synthetic', run_id=rid, state=current['state'],
                            counts=[1, 1, 1], host_tasks=len(rows), receipts=1, source_clean=True)))
        raise SystemExit(0)

    # Exercise the same stdio launcher shipped with the Bot rather than
    # calling the runtime's demo-mcp command directly.
    (d/'shared.port').write_text(swport)

    def orca_call(name,conversation):
        request = dict(jsonrpc='2.0',id=1,method='tools/call',params=dict(name=name,arguments=dict(conversation=conversation)))
        payload = json.loads(run(sys.executable,orca,stdin=json.dumps(request)+'\n',ev=senv))['result']
        assert not payload['isError'], payload
        return json.loads(payload['content'][0]['text'])

    tenv = dict(senv, PATH=os.environ["PATH"], T3CODE_HOME=str(d / "t3"))
    t3dir = d / "t3"
    tc = t3dir / "userdata"
    tc.mkdir(parents=True)
    provider = dict(
        driver="acpRegistry",
        displayName="Swarm Demo",
        enabled=True,
        config=dict(
            source="local",
            enabled=True,
            commandPath=str(ctl),
            commandArgs=["acp", "--demo"],
            customModels=["swarm"],
        ),
    )
    (tc / "settings.json").write_text(
        json.dumps(dict(providerInstances={"swarm-demo": provider}))
    )

    def t3cmd(*a, ok=True):
        return run(
            t3, *a, "--base-dir", str(t3dir), ev=tenv, cwd=repo, ok=ok, timeout=40
        )

    t3cmd("project", "add", str(repo), "--title", "Swarm Demo")
    t3port = port()
    tserver = start(
        "t3.log",
        t3,
        "--base-dir",
        str(t3dir),
        "--host",
        "127.0.0.1",
        "--port",
        t3port,
        "--no-browser",
        ev=tenv,
    )
    waitport(tserver, t3port)
    for _ in range(20):
        if t3cmd("thread", "list", "--project", str(repo), "--json", ok=False):
            break
        time.sleep(0.25)
    reply = json.loads(
        t3cmd(
            "thread",
            "start",
            str(repo),
            "/attach " + rid,
            "--title",
            "Swarm Demo",
            "--provider",
            "swarm-demo",
            "--model",
            "swarm",
            "--wait",
            "--json",
        )
    )
    assert rid in reply["reply"], reply["reply"][:90]
    resume = json.loads(
        t3cmd(
            "thread", "send", reply["threadId"], "SWARM_DEMO_STATUS", "--wait", "--json"
        )
    )
    assert rid in resume["reply"] and "SWARM_OK" in resume["reply"]
    ctlrun('demo-session','orca','local-swarm-bot','session-001','attach',rid)
    for name in ['demo_status','demo_start']:
        view=orca_call(name,'session-001')
        assert view['verified'] and view['run_id']==rid
    assert (
        len(json.loads(ctlrun("list"))) == 1
        and len(json.loads(ctlrun("inspect", rid))["attempts"]) == 2
    )
    say(
        "PASS: Multica custom runtime + T3 Go ACP /attach and follow-up + Orca scoped MCP, one Swarm run and two attempts"
    )

    # Rotate the origin, pre-bind both other clients via the local coordinator.
    # Identical Issue titles are intentionally used to catch accidental title joins.
    import hashlib
    for turn in ('orca','t3'):
        conversation = 'origin-' + turn
        if turn == 'orca':
            rid = orca_call('demo_start',conversation)['run_id']
            assert json.loads(ctlrun('wait',rid,'20'))['state']=='awaiting_review'
            message='/attach '+rid
        else:
            message='SWARM_DEMO_CHECK'
        response=json.loads(t3cmd('thread','start',str(repo),message,'--title','Test '+turn,'--provider','swarm-demo','--model','swarm','--wait','--json'))
        observed=re.search('run=([a-f0-9]{24})',response['reply']).group(1)
        if turn=='t3':
            rid=observed
            ctlrun('demo-session','orca','local-swarm-bot',conversation,'attach',rid)
        assert observed==rid
        assert orca_call('demo_status',conversation)['verified']
        ii=mc('issue','create','--allow-duplicate','--title','SWARM_DEMO_CHECK','--project',pid,'--status','todo')['id']
        sid='ses_'+hashlib.sha256((wid+':'+aid+':'+ii).encode()).hexdigest()[:32]
        ctlrun('demo-session','multica',wid,aid+':'+sid,'attach',rid)
        mc('issue','assign',ii,'--to-id',aid)
        for _ in range(50):
            items=mc('issue','runs',ii)
            if items and items[0]['status'] in ('failed','completed'):break
            time.sleep(.25)
        assert items[0]['status']=='completed' and rid in str(items[0]['result']),items[0]['status']
        receipt(ii, rid, items[0]["id"])
        assert len(json.loads(ctlrun('inspect',rid))['attempts'])==2
        say('PASS: origin',turn,'explicit attachment; one worker and one integration')
    assert len(json.loads(ctlrun('list')))==3
    say('PASS: 3 origins, 3 distinct runs, no duplicate execution')

    def confirm(issue_id, task_id, run_id, *, token=tok, reject=None):
        result = subprocess.run(
            [sys.executable, "-B", B / "confirm_cancel.py", "--root", d, "--issue", issue_id,
             "--task", task_id, "--run", run_id],
            cwd=d, env=dict(env, MULTICA_SERVER_URL=url, MULTICA_WORKSPACE_ID=wid),
            input=token + "\n", capture_output=True, text=True, timeout=6,
        )
        if reject:
            assert result.returncode and reject in result.stderr, result.stderr[:160]
        else:
            assert result.returncode == 0, result.stderr[:160]

    gate.touch()
    # Interrupt only this fixture's attached profile, without cancelling its
    # Multica task. The originating Orca run must still reach review.
    other = orca_call("demo_start", "detach-check")["run_id"]
    attached = mc(
        "issue", "create", "--allow-duplicate", "--title", "SWARM_DEMO_CHECK",
        "--project", pid, "--status", "todo",
    )["id"]
    sid = "ses_" + hashlib.sha256(f"{wid}:{aid}:{attached}".encode()).hexdigest()[:32]
    ctlrun("demo-session", "multica", wid, aid + ":" + sid, "attach", other)
    mc("issue", "assign", attached, "--to-id", aid)
    for _ in range(50):
        active = mc("issue", "runs", attached, "--active")
        if active and active[0]["status"] == "running":
            pid_file = d / (active[0]["id"] + ".pid")
            if pid_file.exists():
                break
        time.sleep(.15)
    else:
        raise AssertionError("attached profile did not start")
    time.sleep(.6)
    child = int(pid_file.read_text())
    assert str(ad) in run("/bin/ps", "-p", str(child), "-o", "command=")
    os.kill(child, signal.SIGTERM)
    for _ in range(50):
        rows = mc("issue", "runs", attached)
        if any(row["id"] == active[0]["id"] and row["status"] == "failed" for row in rows):
            break
        time.sleep(.15)
    else:
        raise AssertionError("interrupted profile did not detach")
    gate.unlink()
    completed = json.loads(ctlrun("wait", other, "20"))
    assert completed["state"] == "awaiting_review", completed["state"]
    assert len(json.loads(ctlrun("inspect", other))["attempts"]) == 2
    say("PASS: bare SIGTERM detached the Multica profile; Orca-origin Run verified once")

    gate.touch()
    prior={r['id'] for r in json.loads(ctlrun('list'))}
    ci=mc('issue','create','--allow-duplicate','--title','SWARM_DEMO_CHECK','--project',pid,'--assignee-id',aid,'--status','todo')['id']
    for _ in range(50):
        active=mc('issue','runs',ci)
        extra=[x for x in json.loads(ctlrun('list')) if x['id'] not in prior]
        if active and extra and extra[0]['state']=='running':break
        time.sleep(.15)
    assert active and len(extra)==1 and extra[0]['state']=='running'
    task_id = active[0]["id"]
    target = extra[0]["id"]
    proof = d / f"cancel-{task_id}"
    confirm(ci, task_id, target, token="", reject="member authentication required")
    confirm(ci, task_id, target, token="mat_fixture", reject="member authentication required")
    confirm(ci, task_id, target, token="invalid", reject="API refused")
    confirm(ci, task_id, target, reject="no explicit member cancellation")
    confirm(iid, task_id, target, reject="task not found")
    assert not proof.exists()
    mc("issue", "cancel-task", task_id)
    confirm(ci, task_id, other, reject="did not originate")
    confirm(ci, task_id, rs[0]["id"], reject="did not originate")
    assert not proof.exists()
    say("PASS: refused unauthenticated, task-token, active, mismatched and foreign-origin confirmations")
    confirm(ci, task_id, target)
    confirmed_at = time.monotonic()
    for _ in range(50):
        interrupted=json.loads(ctlrun('inspect',extra[0]['id']))
        if interrupted['state']=='cancelled':break
        time.sleep(.15)
    assert interrupted['state']=='cancelled',interrupted['state']
    assert proof.is_dir() and not (proof / "receipt.json").exists()
    assert len(interrupted['attempts'])==1
    assert not any(
        c["content"].startswith("[swarm-demo:v1]")
        for c in mc("issue", "comment", "list", ci, "--full")
    )
    assert len(mc("issue", "runs", iid)) == 3
    say('PASS: Multica issue cancel stopped only the target Swarm run')
    confirm(ci, task_id, target, reject="receipt already issued")
    time.sleep(max(0, confirmed_at + 5.1 - time.monotonic()))
    confirm(ci, task_id, target, reject="stale or invalid member cancellation")
    assert not (proof / "receipt.json").exists()
    say("PASS: no reissue after consumption or expiry of the server cancellation")
