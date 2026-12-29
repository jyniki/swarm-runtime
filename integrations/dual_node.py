#!/usr/bin/env python3
"""SW-012/013: isolated Go peers over SSH; optionally exercise a private Git channel."""

import argparse
import hashlib
import inspect
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time

from fixture import add_source_options, provider_arguments, selected_sources
from fixture import binary, demo_keys, demo_providers, without_provider_keys, worker_overlap_ns
from interval_demo import GOAL, VERIFY, verify_demo_writes, verify_evidence, verify_routes

# Run identical source on each host. The origin is an offline identity label only.
# Only the peer publishes, exclusively into its own temporary bare repository.
BASELINE = r"""
import pathlib, os, subprocess
from pathlib import Path
repo = root/'demo'
repo.mkdir()
def git(*args):
    env = dict(PATH='/usr/bin:/bin', HOME=str(root), GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1',
               GIT_AUTHOR_DATE='2020-01-01T00:00:00Z', GIT_COMMITTER_DATE='2020-01-01T00:00:00Z')
    return subprocess.check_output(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgsign=false',
        '-c', 'user.name=Fixture','-c','user.email=test@example.invalid',*args],
        cwd=repo, env=env, text=True).strip()
git('init','-q')
git('remote','add','origin','https://example.invalid/swarm/demo.git')
(repo/'README').write_text('SWARM-DEMO-PARITY\n')
(repo/'verify.py').write_text(VERIFY)
git('add','README','verify.py');git('commit','-qm','synthetic baseline');sha=git('rev-parse','HEAD')
"""

# A remote fixed action records its own invocation outside the checkout. The
# count is independent of the coordinator's view of duplicate attempts.
IDENTIFY = r"""
import subprocess,sys
from pathlib import Path
if Path('README').read_text()!='SWARM-DEMO-PARITY\n':raise SystemExit(2)
head=subprocess.check_output(['git','rev-parse','HEAD'], text=True).strip()
with (Path(__file__).parent/'invocations').open('a') as log:print(head,file=log)
if len(sys.argv)>1:Path('peer.txt').write_text('peer\n')
print(head)
"""

# Setup and each new SSH invocation must execute the inode they just checked,
# even when a release path or the default symlink changes between requests.
PEER_RUNNER = r"""
import hashlib, json, os, subprocess, sys
from pathlib import Path
home=Path.home()
exe=home/'.local/opt/swarm'/RELEASE/'swarmctl' if RELEASE else home/'.local/bin/swarmctl'
def checked(*args, stream=False, **kwargs):
    if RELEASE and exe.resolve(strict=True)!=exe:raise SystemExit('unexpected release symlink')
    with exe.open('rb') as program:
        digest=hashlib.sha256(program.read()).hexdigest()
        if digest!=EXPECTED:raise SystemExit('unexpected peer binary')
        fd=program.fileno()
        command=subprocess.check_call if stream else subprocess.check_output
        return digest,command([exe,*args],executable=f'/proc/self/fd/{fd}',pass_fds=(fd,),**kwargs)
"""

NODE_WRAPPER = r"""
import time
base=Path(__file__).resolve().parent
op=sys.argv[1]
if op not in ('node-probe','node-exec','node-worker','node-receipt'):raise SystemExit(2)
env=dict(HOME=str(base),SWARM_HOME=str(base/'state'),PATH='/usr/bin:/bin')
if op in ('node-worker','node-probe'):
    env.update(PATH=str(home/'.local/bin')+':/usr/bin:/bin')
if op=='node-worker':
    if DIRECT:
        env.update(**demo_providers(home,key_sources=SOURCES)[1])
    checked(op,*FLAGS,stream=True,env=env,cwd=base)
    raise SystemExit(0)
raw=sys.stdin.buffer.read()
job=json.loads(raw)
if DIRECT and job.get('model_policy') and op=='node-probe':
    env.update(**demo_providers(home,key_sources=SOURCES)[1])
_,reply=checked(op,*(FLAGS if op=='node-probe' and job.get('model_policy') else []),input=raw,env=env,cwd=base)
if op=='node-exec' and not job.get('model_policy') and job['Task']['id']=='lost':
    if not (base/'state/node-jobs'/job['ID']/'receipt.json').is_file():raise SystemExit(99)
    print('SWARM_SYNTHETIC_RECEIPT_DURABLE',flush=True)
    time.sleep(.5)
else:
    sys.stdout.buffer.write(reply)
"""

# Only our child SSH transport is terminated. Do not reuse or affect an SSH
# control master, running service, firewall, or host connection configuration.
SSH_SHIM = r"""#!/usr/bin/env python3
import os, subprocess, sys
from pathlib import Path
args=[REAL_SSH,'-S','none','-o','ControlMaster=no','-o','BatchMode=yes','-o','ClearAllForwardings=yes','-o','StrictHostKeyChecking=yes',*sys.argv[1:]]
if args[-1]!='node-exec':os.execv(args[0],args)
proc=subprocess.Popen(args,stdin=sys.stdin,stdout=subprocess.PIPE)
try:
    line=proc.stdout.readline()
    if line==b'SWARM_SYNTHETIC_RECEIPT_DURABLE\n':
        proc.kill();proc.wait(timeout=5)
        (Path(__file__).parent/'interrupted').touch(exist_ok=False)
        sys.exit(255)
    sys.stdout.buffer.write(line+proc.stdout.read())
    sys.exit(proc.wait(timeout=5))
finally:
    if proc.poll() is None:proc.kill();proc.wait(timeout=5)
"""


def check_recovery(cli, root, submit, sha):
    rid = submit()
    r = cli("wait", rid, "45", expect=1)
    assert r["state"] == "blocked" and (root / "interrupted").is_file(), r.get("reason")
    assert len(r["attempts"]) == 1 and r["attempts"][0]["status"] == "unknown"
    attempt = r["attempts"][0]["id"]
    assert submit() == rid
    cli("retry", rid, "lost", expect=1)
    cli("recover", rid, attempt)
    r = cli("wait", rid, "45")
    assert r["state"] == "awaiting_review"
    records = [a for a in r["attempts"] if a["kind"] == "worker"]
    assert len(records) == 1 and records[0]["id"] == attempt and records[0]["result"]["text"] == sha
    return r


def attempt_summary(a):
    # No prompt, error text, stderr, patch or model output in the gate report.
    item = {k: a.get(k) for k in ("id", "task", "kind", "node", "status", "failure_class")}
    result = a.get("result") or {}
    for key in ("git_ref", "commit", "jcode_diagnostic", "jcode_write_calls"):
        if key in result:
            item[key] = result[key]
    return item


def verify_live(row, report, policy):
    attempts = row["attempts"]
    assert sorted(a["kind"] for a in attempts) == ["integration", "plan", "review", "worker", "worker"]
    assert all(a["status"] == "done" and not a.get("reused_from") for a in attempts)
    verify_demo_writes(a for a in attempts if a["kind"] == "worker")
    verify_evidence(row, report)
    assert row["goal"]["verified"] and row["revision"] == 1
    verify_routes(attempts, report["calls"], policy)


def check_delivery(cli, git, remote_script, root, sha, live, studio, env, evidence):
    def submit(key, tasks, checks):
        body = dict(
            project="demo",
            goal="isolated candidate",
            mode="hybrid",
            commander="manual",
            tasks=tasks,
            checks=checks,
        )
        return cli("submit", "-", "--key", key, body=json.dumps(body))["id"]

    def inspect(row, expected):
        workers = [a for a in row["attempts"] if a["kind"] == "worker"]
        assert sorted(a["node"] for a in workers) == sorted(expected)
        assert all(a["status"] == "done" and a["result"]["passed"] for a in workers)
        assert sum(a["kind"] == "integration" and a["status"] == "done" for a in row["attempts"]) == 1
        (peer,) = [a for a in workers if a["node"] == "peer"]
        ref = peer["result"]["git_ref"]
        commit = peer["result"]["commit"]
        assert ref == "refs/swarm/candidates/" + peer["id"] and git("rev-parse", commit + "^") == sha
        work = Path(row["delivery"]).resolve(strict=True)
        assert work.is_relative_to(root / "trees") and not git("status", "--porcelain")
        assert not git("for-each-ref", "--format=%(refname)", "refs/swarm/candidates")
        patch = subprocess.check_output(
            [
                "git",
                "-C",
                work,
                "diff",
                "--cached",
                "--no-ext-diff",
                "--no-textconv",
                "--no-renames",
                "--binary",
                "--full-index",
                sha,
                "--",
            ],
            env={
                "PATH": "/usr/bin:/bin",
                "HOME": str(root),
                "GIT_CONFIG_GLOBAL": "/dev/null",
                "GIT_CONFIG_NOSYSTEM": "1",
            },
        )
        digest = hashlib.sha256(patch).hexdigest()
        (integration,) = [a for a in row["attempts"] if a["kind"] == "integration"]
        assert patch and digest == integration["result"]["sha256"]
        if row.get("goal"):
            assert digest == row["goal"]["delivery_hash"]
        # The hub is private and empty between scenarios. Never touch a project remote.
        remote_script(
            f"expected={commit!r}\nref={ref!r}\n"
            + """
import subprocess
def hub(*args):
    return subprocess.check_output(['git','-C',root/'hub.git',*args],env={'PATH':'/usr/bin:/bin'},text=True).strip()
assert hub('for-each-ref','--format=%(objectname) %(refname)')==expected+' '+ref
hub('update-ref','-d',ref,expected)
assert not hub('for-each-ref')
"""
        )
        return dict(
            run=row["id"],
            workers=len(workers),
            integrations=1,
            delivery_sha256=digest,
            candidate_commit=commit,
            candidate_ref=ref,
            ref_removed=True,
            original_clean=True,
        )

    def task(name):
        return dict(id=name, node="peer", action="write", write=["peer.txt"], goal="write peer.txt")

    result = {}
    if not live:
        local = dict(
            id="mac", node="local", action="localwrite", write=["local.txt"], goal="write local.txt"
        )
        rid = submit("normal", [local, task("linux")], ["both"])
        normal = cli("wait", rid, "45")
        assert normal["state"] == "awaiting_review" and len(normal["attempts"]) == 3
        result["fixed"] = inspect(normal, ["local", "peer"])
        recovered = check_recovery(cli, root, lambda: submit("lost", [task("lost")], []), sha)
        assert (Path(recovered["delivery"]) / "peer.txt").read_text() == "peer\n"
        result["lost"] = inspect(recovered, ["peer"])
    if live:
        if studio:
            hostenv = {k: env[k] for k in ("PATH", "HOME", "SWARM_HOME")}
            hostenv.update(
                STUDIO_TEST_MODE="hybrid", STUDIO_TEST_ADDRESS=env["SWARM_ADDR"], STUDIO_TEST_GOAL=GOAL
            )
            bridge = subprocess.run(
                ["swift", "test", "--filter", "BridgeTests.testIsolatedRuntime"],
                cwd=studio,
                env=hostenv,
                stdout=sys.stderr,
                timeout=340,
            )
            (only,) = cli("list")
            rid = only["id"]
        else:
            rid = cli(
                "run",
                "--project",
                "demo",
                "--mode",
                "hybrid",
                "--key",
                "live-" + secrets.token_hex(12),
                "--checks",
                "model",
                "--scope",
                "intervals.py,serialize.py",
                "--protected",
                "verify.py,README",
                "--acceptance",
                "All verify.py checks pass, only two requested files change.",
                GOAL,
            )["id"]
        for _ in range(450):
            row = cli("inspect", rid)
            if row["state"] in ("ready", "blocked", "cancelled", "waiting", "paused"):
                break
            time.sleep(0.5)
        evidence["observed"] = dict(
            run=rid, state=row["state"], attempts=[attempt_summary(a) for a in row["attempts"]]
        )
        report = None
        if not any(a["status"] == "running" for a in row["attempts"]):
            report = cli("evidence", rid)
            evidence["observed"]["calls"] = report["calls"]
        if report is None or row["state"] != "ready" or (studio and bridge.returncode):
            raise RuntimeError(("hybrid delivery incomplete", rid, row["state"]))
        if studio:
            assert row["goal"]["accepted"] and row["request"]["source"] == "studio"
        workers = [a for a in row["attempts"] if a["kind"] == "worker"]
        assert len(row["attempts"]) == 5
        overlap = worker_overlap_ns(workers)
        verify_live(row, report, cli("route-check")["routing"])
        assert all(a["result"].get("routes") for a in workers)
        work = Path(row["delivery"])
        assert (work / "verify.py").read_text() == VERIFY
        assert (
            subprocess.check_output(
                [sys.executable, "-B", work / "verify.py"], text=True, cwd=work, env=without_provider_keys()
            ).strip()
            == "verified"
        )
        assert git("-C", str(work), "diff", "--cached", "--name-only", sha).splitlines() == [
            "intervals.py", "serialize.py"
        ]
        result["live"] = dict(
            inspect(row, ["local", "peer"]),
            parallel=True,
            worker_overlap_ns=overlap,
            checks_replayed=True,
            nodes=[a["node"] for a in workers],
            attempts=evidence["observed"]["attempts"],
            evidence=report,
        )
    return result


def peer_runner(release, expected, *, sources=None, access='coordinator'):
    if release is not None and not re.fullmatch("[0-9a-f]{7,40}", release):
        raise ValueError("expected a 7-40 digit lowercase Git revision")
    if not re.fullmatch("[0-9a-f]{64}", expected):
        raise ValueError("expected full binary SHA-256")
    if access != 'direct':
        sources = {}
    return (f"DIRECT={access == 'direct'!r}\nRELEASE={release!r}\nEXPECTED={expected!r}\nSOURCES={sources or {}!r}\nFLAGS={provider_arguments(sources)!r}\n"
            + PEER_RUNNER + inspect.getsource(demo_keys) + "\n" + inspect.getsource(demo_providers))


def verify_peer(candidate, evidence, policy):
    if (evidence['key_sources'] != candidate['key_sources'] or evidence['baseline_sha'] != candidate['baseline'] or policy != candidate['routing']
            or evidence['model_access'] != candidate['model_access']
            or evidence['local_tools'] != candidate['local_tools']
            or any(evidence['peer_tools'][k] != candidate['tools'][k] for k in ('jcode', 'git'))):
        raise RuntimeError('hybrid baseline, policy or tools changed before submission')


def main(argv=None, *, candidate=None, studio=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    add_source_options(parser)
    parser.add_argument(
        "--host", required=True, help="Existing, verified SSH alias; no configuration is changed"
    )
    parser.add_argument("--bin", type=Path, default=Path("bin/swarmctl"))
    parser.add_argument(
        "--git", action="store_true", help="Use only a new, disposable bare repo on the peer"
    )
    parser.add_argument("--models", action="store_true", help="Verify model access, no inference")
    parser.add_argument('--model-access', choices=('coordinator','direct'), default='coordinator')
    parser.add_argument("--release", help="Use ~/.local/opt/swarm/<commit>/swarmctl on the Linux peer")
    parser.add_argument("--peer-sha256", required=True, help="Expected installed Linux swarmctl SHA-256")
    args = parser.parse_args(argv)
    sources = selected_sources(parser, args)
    flags = provider_arguments(sources)
    if sources and not args.models:
        parser.error("key selection requires --models")
    if candidate is not None and candidate["key_sources"] != sources:
        raise RuntimeError("key source changed before SSH")
    live = candidate is not None
    if live and not (args.git and args.models):
        parser.error("hybrid acceptance needs --git --models")
    if studio and not live:
        parser.error("Studio acceptance requires the stability gate")
    try:
        runner = peer_runner(args.release, args.peer_sha256, sources=sources, access=args.model_access)
    except ValueError as exc:
        parser.error(str(exc))
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", args.host):
        parser.error("Expected a single SSH alias")
    exe = binary(args.bin)
    if live and (args.release != candidate['head'][:7] or args.peer_sha256 != candidate['linux']
                 or hashlib.sha256(exe.read_bytes()).hexdigest() != candidate['mac']):
        raise RuntimeError('hybrid candidate changed before SSH')
    ssh = shutil.which("ssh")
    if not ssh:
        raise RuntimeError("missing ssh")
    tag = secrets.token_hex(16)
    remote = "/tmp/swarm-dual-" + tag
    header = f"from pathlib import Path\nroot=Path({remote!r})\n"
    ssh_args = [
        ssh,
        "-T",
        "-S",
        "none",
        "-o",
        "ControlMaster=no",
        "-o",
        "BatchMode=yes",
        "-o",
        "ClearAllForwardings=yes",
        "-o",
        "StrictHostKeyChecking=yes",
        "-o",
        "ConnectTimeout=7",
        args.host,
        "python3 -I -B -",
    ]

    def remote_script(source):
        return subprocess.check_output(ssh_args, env=without_provider_keys(), input=header + source, text=True, timeout=25).strip()

    installed = False
    evidence = {"passed": False}
    root = None
    try:
        remote_script("root.mkdir(mode=0o700)\n(root/'marker').write_text(root.name)\n")
        installed = True
        wrapper = "#!/usr/bin/python3 -I\n" + runner + NODE_WRAPPER
        setup = runner + f"VERIFY={VERIFY!r}\nWRAPPER={wrapper!r}\nACTION={IDENTIFY!r}\nCHANNEL={args.git!r}\nMODELS={args.models!r}\n"
        result = json.loads(
            remote_script(
                setup
                + BASELINE
                + """
sha256,_=checked('init','--project',repo,env=dict(HOME=str(root),SWARM_HOME=str(root/'state'),PATH='/usr/bin:/bin'),cwd=root)
(root/'node').write_text(WRAPPER);(root/'node').chmod(0o700)
(root/'identify.py').write_text(ACTION)
cmd=[sys.executable,'-I','-B',str(root/'identify.py')]
cfg=root/'state/config.json';c=json.loads(cfg.read_text())
c.update(roots=[],workspace='git',worktrees=str(root/'trees'),actions={'identify':cmd},jcode_tools='write')
if MODELS and DIRECT:
    c['providers'] = demo_providers(home,key_sources=SOURCES)[0]
if CHANNEL:
    git('init','-q','--bare',str(root/'hub.git'))
    git('remote','add','hub',str(root/'hub.git'))
    c['actions']['write']=cmd+['write']
    c['candidate_push_remote']={'demo':'hub'}
cfg.write_text(json.dumps(c))
print(json.dumps(dict(sha=sha,worker=sha256)))
"""
            )
        )
        assert result["worker"] == args.peer_sha256
        evidence.update(
            remote_sha256=result["worker"],
            remote_release=args.release,
            local_sha256=hashlib.sha256(exe.read_bytes()).hexdigest(),
            engine="go",
            transport="ssh",
            project="synthetic demo",
            live=live,
            key_sources=sources,
        )
        with tempfile.TemporaryDirectory(prefix="swarm-studio-dual-") as tmp:
            root = Path(tmp).resolve()
            generated = {"root": root, "VERIFY": VERIFY}
            exec(BASELINE, generated)
            git = generated["git"]
            repo = generated["repo"]
            sha = generated["sha"]
            assert sha == result["sha"], "independently generated baseline mismatch"
            evidence["baseline_sha"] = sha
            shim = root / "ssh"
            shim.write_text(SSH_SHIM.replace("REAL_SSH", repr(ssh)))
            shim.chmod(0o700)
            state = root / "state"
            with socket.socket() as s:
                s.bind(("127.0.0.1", 0))
                port = s.getsockname()[1]
            env = dict(
                PATH=str(root) + ":" + os.environ["PATH"],
                HOME=str(root),
                SWARM_HOME=str(state),
                SWARM_ADDR="127.0.0.1:" + str(port),
                GIT_CONFIG_NOSYSTEM="1",
                GIT_CONFIG_GLOBAL="/dev/null",
            )
            if os.getenv("SSH_AUTH_SOCK"):
                env["SSH_AUTH_SOCK"] = os.environ["SSH_AUTH_SOCK"]

            keys = {}
            if args.models:
                env["HOME"] = os.environ["HOME"]
                providers, keys = demo_providers(Path.home(), key_sources=sources)

            def cli(*argv, body=None, expect=0):
                with_models = argv[0] == "route-check" or (argv[0] == "nodes" and "--models" in argv)
                p = subprocess.run(
                    [exe, argv[0], *(flags if with_models else []), *argv[1:]],
                    env=env | keys if with_models else env,
                    cwd=repo,
                    input=body,
                    text=True,
                    capture_output=True,
                    timeout=55,
                )
                if p.returncode != expect:
                    raise RuntimeError((argv[0], p.returncode, p.stderr[-260:]))
                if argv[0] == "init" or not p.stdout:
                    return None
                return json.loads(p.stdout)

            def submit(key, *items):
                tasks = [
                    dict(id=k, node=n, action="identify", goal="report checked revision")
                    for k, n in items
                ]
                job = dict(
                    project="demo",
                    commander="manual",
                    mode="hybrid",
                    tasks=tasks,
                    goal="synthetic parity",
                )
                return cli("submit", "-", "--key", key, body=json.dumps(job))["id"]

            cli("init", "--project", str(repo))
            config = state / "config.json"
            c = json.loads(config.read_text())
            c.update(
                nodes={
                    "peer": dict(host=args.host, binary=remote + "/node", projects=["demo"], slots=1)
                },
                actions={"identify": ["git", "rev-parse", "HEAD"]},
                roots=[],
                workspace="git",
                checks={"verify": ["git", "diff", "--exit-code", "HEAD"]},
                require_checks=True,
                project_checks={"demo": ["verify"]},
                worktrees=str(root / "trees"),
                timeout_seconds=35,
            )
            if args.models:
                c["providers"] = providers
                c['nodes']['peer']['model_access'] = args.model_access
            if args.git:
                git("remote", "add", "hub", args.host + ":" + remote + "/hub.git")
                c["nodes"]["peer"]["candidate_fetch_remote"] = {"demo": "hub"}
                c["actions"]["write"] = ["false"]  # Remote only: a misplaced task must fail.
                c["actions"]["localwrite"] = ["sh", "-c", "echo local > local.txt"]
                c["checks"]["verify"] = [
                    "git",
                    "diff",
                    "--exit-code",
                    "HEAD",
                    "--",
                    "README",
                    "verify.py",
                ]
                c["checks"]["both"] = [
                    "sh",
                    "-c",
                    'test "$(cat local.txt)" = local && test "$(cat peer.txt)" = peer',
                ]
                c["checks"]["model"] = [sys.executable, "-B", "verify.py"]
                c.update(
                    max_inference_requests=16,
                    max_tasks=2,
                    max_attempts=5,
                    parallel=2,
                    write_slots=2,
                    max_run_seconds=210,
                    timeout_seconds=100,
                    jcode_tools="write",
                )
            if studio:
                c["checks"] = {"verify": c["checks"]["model"]}
            config.write_text(json.dumps(c))
            if studio:
                subprocess.run(
                    [exe, "studio", "grant", "demo", "--control", "--mode", "hybrid"],
                    env=env,
                    cwd=repo,
                    capture_output=True,
                    check=True,
                )
            proc = subprocess.Popen([exe, "serve", *flags], env=env | keys, cwd=root)
            try:
                for _ in range(100):
                    if proc.poll() is not None:
                        raise RuntimeError("coordinator exited")
                    try:
                        with socket.create_connection(("127.0.0.1", port), 0.2):
                            break
                    except OSError:
                        time.sleep(0.1)
                else:
                    raise TimeoutError("coordinator not ready")
                health = cli(
                    "nodes",
                    "check",
                    "peer",
                    "demo",
                    "--base",
                    sha,
                    *(["--models"] if args.models else []),
                    *(["--write"] if args.git else []),
                )
                assert health["engine"] == "go" and health["base"] == sha and health["os"] == "linux"
                assert health["candidate_push"] == args.git
                evidence["preflight"] = {
                    "base": sha,
                    "write": args.git,
                    "protocol": health["protocol"],
                    "version": health["version"],
                }
                if args.models:
                    evidence["local_tools"] = {
                        key: subprocess.check_output([key,"--version"], env=env, cwd=root, timeout=8,
                                                     text=True).strip().splitlines()[0][:96]
                        for key in ("codex", "jcode", "git")
                    }
                    evidence["peer_tools"] = json.loads(remote_script("""
import os, json, subprocess
home = Path.home()
env = dict(HOME=str(home), PATH=str(home/'.local/bin')+':/usr/bin:/bin')
print(json.dumps({k: subprocess.check_output([k, '--version'], env=env, text=True,
                                             timeout=8).strip().splitlines()[0][:96]
                  for k in ('jcode','git')}))
"""))
                if args.models:
                    policy = cli("route-check")["routing"]
                    assert health['worker_channel'] == 'worker/5' and health['model_access'] == args.model_access
                    evidence.update(model_access=args.model_access, routing=policy)
                    assert health["model_policy"] == policy["policy_fingerprint"]
                    evidence["policy"] = health["model_policy"]
                if live:
                    verify_peer(candidate, evidence, policy)
                git("remote", "set-url", "origin", "https://example.invalid/not-the-demo.git")
                cli("nodes", "check", "peer", "demo", expect=1)
                git("remote", "set-url", "origin", "https://example.invalid/swarm/demo.git")
                evidence["wrong_origin"] = "rejected"
                if live:
                    evidence["entry"] = "studio-bridge" if studio else "cli"
                    evidence["delivery"] = check_delivery(
                        cli, git, remote_script, root, sha, live, studio, env, evidence
                    )
                else:
                    share = submit("parity", ("local", "local"), ("peer", "peer"))
                    r = cli("wait", share, "45")
                    assert r["state"] == "awaiting_review"
                    assert {
                        (a["node"], a["result"]["text"]) for a in r["attempts"] if a["kind"] == "worker"
                    } == {("local", sha), ("peer", sha)}
                    evidence["parity"] = "matched"
                    if args.git:
                        evidence["delivery"] = check_delivery(
                            cli, git, remote_script, root, sha, live, studio, env, evidence
                        )
                    else:
                        check_recovery(cli, root, lambda: submit("lost", ("lost", "peer")), sha)
                    evidence["lost_receipt"] = (
                        "blocked, duplicate suppressed, original attempt recovered"
                    )
                    (repo / "local-only").write_text("revision only on coordinator\n")
                    git("add", "local-only")
                    git("commit", "-qm", "negative test")
                    assert git("rev-parse", "HEAD") != sha
                    bad = submit("mismatch", ("mismatch", "peer"))
                    r = cli("wait", bad, "45", expect=1)
                    assert r["state"] == "blocked" and len(r["attempts"]) == 1
                    assert r["attempts"][0]["status"] == "failed" and "git" in r["attempts"][0]["error"]
                    assert not git("status", "--porcelain")
                    evidence["unknown_sha"] = "rejected before worker action"
                counts = json.loads(
                    remote_script("""
import json,subprocess
jobs=list((root/'state/node-jobs').iterdir())
log=root/'invocations'
print(json.dumps(dict(calls=log.read_text().splitlines() if log.exists() else [],
                      trees=len(list((root/'trees').glob('**/.git'))),
                      clean=not subprocess.check_output(['git','-C',str(root/'demo'),'status','--porcelain'],env={'PATH':'/usr/bin:/bin'}),
                      receipts=sum((x/'receipt.json').is_file() for x in jobs))))
""")
                )
                if live:
                    assert [row["id"] for row in cli("list")] == [evidence["delivery"]["live"]["run"]]
                n = 0 if live else 2 + int(args.git)
                assert counts == {
                    "calls": [sha] * n,
                    "trees": 0,
                    "clean": True,
                    "receipts": n + int(live),
                }, counts
                evidence.update(remote_fixed_actions=len(counts["calls"]), receipts=counts["receipts"])
            finally:
                if proc.poll() is None:
                    proc.terminate()
                    try:
                        proc.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait(timeout=5)
        evidence.pop("observed", None)
        evidence["passed"] = True
    finally:
        evidence["local_cleanup"] = root is not None and not root.exists()
        if installed:
            cleaned = remote_script("""
import re,shutil
if root.parent!=Path('/tmp') or not re.fullmatch('swarm-dual-[0-9a-f]{32}',root.name):raise SystemExit(3)
if root.is_symlink() or (root/'marker').read_text()!=root.name:raise SystemExit(4)
shutil.rmtree(root)
print(not root.exists())
""")
            if cleaned != "True":
                raise RuntimeError("remote cleanup not verified: " + remote)
            evidence["remote_cleanup"] = True
        print(json.dumps(evidence, sort_keys=True, indent=2), flush=True)


if __name__ == "__main__":
    main()
