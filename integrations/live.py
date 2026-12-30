#!/usr/bin/env python3
"""Opt-in, bounded live model check on an isolated synthetic Git repository."""

import argparse
import hashlib
import importlib.util
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path

from fixture import add_source_options, provider_arguments, selected_sources
from fixture import binary, demo_keys, demo_providers, fixture_env, without_provider_keys, worker_overlap_ns
from interval_demo import (
    ACCEPTANCE, GOAL, REPAIR_CHECK, VERIFY, check_failure, verify_demo_writes, verify_evidence, verify_routes,
)
import stability_gate


class ProviderConfigError(RuntimeError):
    pass


def demo_goal(repair):
    return GOAL + (' Also implement additional requirements if reported in verify.py failure output.' if repair else '')


def demo_limits(*, repair, question):
    return dict(max_inference_requests=28 if repair else (20 if question else 16),
                max_tasks=2, max_attempts=9 if repair else 5, parallel=2, write_slots=2,
                max_run_seconds=210, timeout_seconds=100)


def prepare(exe, root, client, *, repair=False, question=False, provider_file=None, key_sources=None):
    repo = root / "demo"
    repo.mkdir()
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    state = root / "state"
    try:
        providers, keys = demo_providers(Path.home(), provider_file=provider_file, key_sources=key_sources)
    except (OSError, ValueError, RecursionError):
        raise ProviderConfigError('Provider configuration unavailable; repeat preflight') from None
    env = fixture_env(root, state, port, live=True)

    def run(*args, data=None, timeout=35):
        return subprocess.check_output(
            args, cwd=repo, env=env | keys if args[:2] == (exe, "route-check") else env, input=data, text=True, timeout=timeout
        ).strip()

    def ctl(*args, data=None):
        return json.loads(run(exe, *args, data=data))

    run("git", "init", "-q")
    (repo / "verify.py").write_text(
        VERIFY.replace("print('verified')", REPAIR_CHECK + "print('verified')")
        if repair
        else VERIFY
    )
    run("git", "add", "verify.py")
    run(
        "git",
        "-c",
        "user.name=Demo",
        "-c",
        "user.email=demo@example.invalid",
        "-c",
        "commit.gpgsign=false",
        "commit",
        "-qm",
        "interval demo",
    )
    run(exe, "init", "--project", repo)
    cf = state / "config.json"
    cfg = json.loads(cf.read_text())
    cfg.update(
        providers=providers, roots=[],
        worktrees=str(root / "trees"),
        workspace="git",
        checks={
            "verify": [
                sys.executable,
                "-I",
                "-B",
                "-c",
                "import sys,runpy;sys.path.insert(0,'.');runpy.run_path('verify.py')",
            ]
        },
        project_checks={"demo": ["verify"]},
        require_checks=True,
        jcode_tools="write",
        **demo_limits(repair=repair, question=question),
    )
    cf.write_text(json.dumps(cfg))
    if client:
        run(exe, client, "grant", "demo", "--control", *(["--questions"] if question else []))
    status = ctl("route-check", *provider_arguments(key_sources))
    assert status["route_available"]
    return ctl, run, env | keys, status["routing"]


@contextmanager
def coordinator(exe, root, env, flags=()):
    port = int(env["SWARM_ADDR"].rsplit(":", 1)[1])
    proc = subprocess.Popen(
        [exe, "serve", *flags], cwd=root, env=env, stderr=subprocess.DEVNULL
    )
    try:
        for _ in range(100):
            if proc.poll() is not None:
                raise RuntimeError("service stopped")
            try:
                with socket.create_connection(("127.0.0.1", port), 0.2):
                    break
            except OSError:
                time.sleep(0.05)
        else:
            raise TimeoutError("service unavailable")
        yield proc
    finally:
        if proc.poll() is None:
            proc.terminate()
        proc.wait(timeout=30)


@contextmanager
def service(exe, root, client, *, repair=False, question=False, pin=None, provider_file=None):
    if pin is not None and pin['binary_sha256'] != stability_gate.digest(exe):
        raise RuntimeError('binary changed since preflight')
    sources = (pin or {}).get('key_sources')
    prepared = prepare(exe, root, client, repair=repair, question=question, provider_file=provider_file,
                       key_sources=sources)
    if pin is not None:
        verify_preflight(pin, stability_gate.digest(exe), prepared[3])
    with coordinator(exe, root, prepared[2], provider_arguments(sources)):
        ctl, run, env, policy = prepared
        yield ctl, run, without_provider_keys(env), policy


def exercise(exe, destination, *, entry="cli", studio=None, multica=None, question=False, pin=None, provider_file=None):
    if question and entry != "studio":
        raise ValueError("question requires isolated Studio")
    repair = entry == "repair"
    destination.mkdir(mode=0o700, parents=True, exist_ok=False)
    gateway = destination / "gateway"
    receipt = stability_gate.local_gateway(exe, gateway, entry)
    with tempfile.TemporaryDirectory(prefix="swarm-studio-live-") as tmp:
        root = Path(tmp).resolve()
        with service(
            exe,
            root,
            entry if entry in ("studio", "multica", "orca") else None,
            repair=repair, question=question, pin=pin, provider_file=provider_file,
        ) as (ctl, run, env, policy):
            stability_gate.verify_local_gateway(exe, gateway, receipt, policy)
            task_limit = json.loads((root / "state/config.json").read_text())["max_tasks"]
            client_ok = True

            def submit(fn, *args, **kw):
                nonlocal client_ok
                try:
                    return fn(*args, **kw)
                except (Exception, SystemExit) as exc:
                    rows = ctl("list")
                    if len(rows) != 1:
                        raise
                    client_ok = False
                    print(
                        "host failed after submission:",
                        type(exc).__name__,
                        str(exc)[:120] if fn.__name__ == "submit_t3" else "",
                        flush=True,
                    )
                    return rows[0]["id"]

            if entry == "studio":
                hostenv = {
                    k: env[k]
                    for k in (
                        "PATH",
                        "HOME",
                        "SWARM_HOME",
                        "TMPDIR",
                        "USER",
                        "DEVELOPER_DIR",
                        "SDKROOT",
                    )
                    if k in env
                }
                hostenv.update(
                    STUDIO_TEST_ADDRESS=env["SWARM_ADDR"],
                    STUDIO_TEST_MODE="live",
                    STUDIO_TEST_GOAL=GOAL,
                    STUDIO_TEST_QUESTION="1" if question else "0",
                )
                bridge = subprocess.run(
                    ["swift", "test", "--filter", "BridgeTests"], check=False, env=hostenv,
                    cwd=studio, timeout=340, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                )
                print(bridge.stdout, flush=True)
                client_ok = bridge.returncode == 0 and (
                    not question or "Studio live question: check:verify, one answer, unchanged attempts" in bridge.stdout
                )
                (rid,) = [r["id"] for r in ctl("list")]
            elif entry == "t3":
                from model_chain_t3 import submit_t3

                local = {k: env[k] for k in ["PATH", "SWARM_HOME", "SWARM_ADDR"]}
                local.update(
                    HOME=str(root),
                    XDG_CONFIG_HOME=str(root / "cfg"),
                    GIT_CONFIG_GLOBAL="/dev/null",
                    GIT_CONFIG_NOSYSTEM="1",
                )
                rid = submit(submit_t3, exe, ctl, local, root, goal=GOAL)
            elif entry == "orca":
                from model_chain_orca import submit_orca

                rid = submit(submit_orca, exe, ctl, env, root, goal=GOAL)
            elif entry == "multica":
                rid = submit(multica, ctl, env, root)
            else:
                rid = ctl(
                    "run",
                    "--project",
                    "demo",
                    "--mode",
                    "local",
                    "--key",
                    "live-once",
                    "--scope",
                    "intervals.py,serialize.py",
                    "--protected",
                    "verify.py",
                    "--acceptance",
                    ACCEPTANCE,
                    demo_goal(repair),
                )["id"]
            print("Run:", rid, flush=True)
            for _ in range(450):
                row = ctl("inspect", rid)
                if row["state"] in (
                    "ready",
                    "blocked",
                    "cancelled",
                    "paused",
                    "waiting",
                ) and not any(a["status"] == "running" for a in row["attempts"]):
                    break
                time.sleep(0.5)
            else:
                raise TimeoutError("live run deadline")
            evidence = ctl("evidence", rid)
            attempts = row["attempts"]
            workers = [
                a for a in attempts if a["kind"] == "worker" and a["status"] == "done"
            ]
            counts = [
                len(ctl("list")),
                len(workers),
                sum(a["kind"] == "integration" for a in attempts),
            ]
            summary = {
                "binary_sha256": hashlib.sha256(Path(exe).read_bytes()).hexdigest(),
                "preflight": pin,
                "gateway_summary_sha256": receipt["files"]["summary.json"],
                "gateway_rechecked": False,
                "entry": entry,
                "client_ok": client_ok,
                "side_question_verified": client_ok if question else None,
                "synthetic_host_identity": entry == "orca",
                "models": "configured",
                "model_origin": "unverified",
                "policy": policy,
                "counts": counts,
                "verified": row["goal"]["verified"],
                "attempts": [(a["kind"], a["status"]) for a in attempts],
                "worker_write_calls": [a["result"].get("jcode_write_calls") for a in workers],
                "failed_checks": [
                    {"revision": a["revision"], "check": label}
                    for a in attempts if (label := check_failure(a)) is not None
                ],
                "plans": [
                    {
                        "revision": a["revision"],
                        "status": a["status"],
                        "max_tasks": task_limit,
                        "task_count": len(a["result"].get("plan", [])) if a["result"].get("passed") else None,
                    }
                    for a in attempts if a["kind"] == "plan"
                ],
                "evidence": evidence,
                "source_clean": not run("git", "status", "--porcelain"),
            }
            (destination / "evidence.json").write_text(
                json.dumps(summary, indent=2) + "\n"
            )
            print(row["state"], counts, summary["attempts"], flush=True)
            if row["state"] != "ready":
                print("Failed checks:", summary["failed_checks"], flush=True)
                print(
                    "Failure detail:",
                    [
                        (
                            a["kind"],
                            a.get("error", "")[:120].replace(str(root), "<demo>"),
                        )
                        for a in attempts
                        if a["status"] != "done"
                    ],
                )
                print(
                    "Stop:",
                    row.get("reason", "")[:280].replace(str(root), "<demo>"),
                    file=sys.stderr,
                )
                raise SystemExit(1)
            assert summary["verified"] and summary["source_clean"]
            if repair:
                assert (
                    counts == [1, 4, 2]
                    and row["revision"] == 2
                    and row["goal"]["repairs"] == 1
                )
                failed, passed = [a for a in attempts if a["kind"] == "integration"]
                assert (
                    failed["status"] == "superseded"
                    and failed["failure_class"] == "check_failed"
                )
                assert "Correction required" in failed["result"]["text"]
                assert passed["status"] == "done" and passed["revision"] == 2
                assert all(e["revision"] == 2 for e in row["goal"]["evidence"])
                summary["repairs_log"] = row["goal"]["repairs_log"]
            else:
                assert counts == [1, 2, 1] and len(attempts) == 5
            for revision in range(1, row["revision"] + 1):
                batch = [a for a in workers if a["revision"] == revision]
                verify_demo_writes(batch)
                worker_overlap_ns(batch)
            work = Path(row["delivery"])
            assert work.is_relative_to(root / "trees")
            patch = subprocess.check_output(
                [
                    "git",
                    "diff",
                    "--no-ext-diff",
                    "--no-textconv",
                    "--no-renames",
                    "--cached",
                    "--binary",
                    "--full-index",
                    row["request"]["base"],
                    "--",
                ],
                cwd=work,
                env=env,
            )
            sha = hashlib.sha256(patch).hexdigest()
            assert sha == row["goal"]["delivery_hash"]
            (destination / "delivery.patch").write_bytes(patch)
            for file in ("verify.py", "intervals.py", "serialize.py"):
                (destination / file).write_bytes((work / file).read_bytes())
            assert run(sys.executable, "-B", destination / "verify.py") == "verified"
            verify_evidence(row, evidence)
            summary.update(
                delivery_hash=sha,
                checks_replayed=True,
                parallel=True,
                verified_routes=False,
            )
            try:
                verify_routes(attempts, evidence["calls"], policy)
                summary["verified_routes"] = True
                summary["service_effort_reports"] = sum(
                    c["reported_effort"] != "unknown" for c in evidence["calls"]
                )
                stability_gate.verify_local_gateway(exe, gateway, receipt, policy)
                summary["gateway_rechecked"] = True
            finally:
                (destination / "evidence.json").write_text(
                    json.dumps(summary, indent=2) + "\n"
                )
            assert client_ok
            print("Verified delivery:", sha)


def verify_preflight(pin, digest, policy):
    if pin['binary_sha256'] != digest or pin['policy_fingerprint'] != policy.get('policy_fingerprint'):
        raise RuntimeError('binary or provider configuration changed since preflight')


def offline_route(exe, providers, sources):
    with tempfile.TemporaryDirectory(prefix='swarm-route-check-') as tmp:
        root = Path(tmp).resolve()
        env = {'HOME': str(root), 'SWARM_HOME': str(root/'state'), 'PATH': str(root)}
        subprocess.run([exe, 'init'], cwd=root, env=env, capture_output=True, check=True, timeout=10)
        config = root/'state/config.json'
        cfg = json.loads(config.read_bytes())
        cfg['providers'] = providers
        config.write_text(json.dumps(cfg))
        env.update(dict.fromkeys(sources.values(), 'offline-marker'))
        result = subprocess.run([exe, 'route-check', *provider_arguments(sources)], cwd=root, env=env, capture_output=True, timeout=10)
        status = json.loads(result.stdout)
        if status.get('protocol') != 'swarm/6' or status.get('check') != 'route-check':
            return 'runtime_mismatch', None
        if result.returncode or status.get('route_available') is not True:
            return 'invalid', None
        policy = status['routing']
        fingerprint = policy['policy_fingerprint']
        if (policy['provider_version'] != 'native/8' or policy['classifier'] != 'swarm/task-v3'
                or not re.fullmatch('[0-9a-f]{64}', fingerprint)):
            return 'runtime_mismatch', None
        return 'valid', fingerprint


def provider_readiness(exe, key_sources, provider_file=None):
    report = {'providers': 'unchecked'}
    sources = {role: f'SWARM_{role.upper()}_KEY' for role in ('controller', 'worker')}
    sources.update(key_sources or {})
    report['key_sources'] = sources
    report['missing_keys'] = sorted({name for name in sources.values() if name.endswith('_KEY') and not os.getenv(name)})
    initial_keys = demo_keys(sources)
    report['invalid_keys'] = sorted(name for name, value in initial_keys.items() if os.getenv(name) and not value)
    try:
        providers, _ = demo_providers(Path.home(), check_keys=False, provider_file=provider_file, key_sources=sources)
    except FileNotFoundError:
        report['providers'] = 'missing'
    except (OSError, ValueError, RecursionError):
        report['providers'] = 'invalid'
    else:
        direct = all(providers.get(role + '_key') for role in ('controller', 'worker'))
        if direct:
            sources = {role: 'provider_file' for role in ('controller', 'worker')}
            report['missing_keys'] = []
            report['invalid_keys'] = []
        else:
            keys = demo_keys(sources)
            report['missing_keys'] = sorted({name for name in sources.values() if not os.getenv(name)})
            report['invalid_keys'] = sorted(name for name, value in keys.items() if os.getenv(name) and not value)
        report['key_sources'] = sources
        if exe is not None:
            try:
                report['providers'], report['policy_fingerprint'] = offline_route(exe, providers, {} if direct else sources)
            except (OSError, ValueError, KeyError, TypeError, AttributeError, subprocess.SubprocessError):
                report['providers'] = 'runtime_error'
    return report


def preflight(exe, entry, studio, question, *, provider_file=None, expected_policy=None, key_sources=None):
    tools = ['git', 'codex', 'jcode']
    if entry == 't3':
        tools.append('t3')
    if entry == 'studio':
        tools.append('swift')
    missing = [tool for tool in tools if not shutil.which(tool)]
    if exe is None:
        missing.append('swarmctl')
    report = dict(check='live-preflight', entry=entry, question=question, missing_tools=missing,
                  ready=False, model_requests=0, runs=0, providers='unchecked',
                  provider_source='default' if provider_file is None else 'explicit',
                  limits=demo_limits(repair=entry == 'repair', question=question),
                  writable=['intervals.py', 'serialize.py'], protected=['verify.py'],
                  goal=demo_goal(entry == 'repair'), acceptance=ACCEPTANCE, synthetic_host_identity=entry == 'orca')
    if entry == 't3' and importlib.util.find_spec('websocket') is None:
        missing.append('python:websocket-client')
    if entry == 'studio':
        found = studio and (studio/'Package.swift').is_file() and (studio/'Tests/StudioCoreTests/BridgeTests.swift').is_file()
        report['studio'] = 'present' if found else 'missing'
    report.update(provider_readiness(exe, key_sources, provider_file))
    sources = report['key_sources']
    if exe is not None:
        report['binary_sha256'] = stability_gate.digest(exe)
    help_text = {}
    if report['providers'] in ('missing', 'invalid'):
        help_text['connection'] = (
            'Use --providers with an absolute path to a Studio export or configure ~/.config/swarm/providers.json. '
            if provider_file is None else 'Check the file selected by --providers. No default file will be used. '
        ) + 'The JSON requires a URL, model ID and protocol for each role; it may also carry controller_key and worker_key.'
    if report['providers'] == 'invalid' and any(name.endswith('_API_KEY') for name in sources.values()):
        help_text['connection'] += (' Each official variable requires its matching HTTPS endpoint and model prefix. '
                                    'Use /anthropic for DeepSeek messages and /v1 for other protocols.')
    if report['missing_keys'] or report['invalid_keys']:
        help_text['credentials'] = (
            'Use a provider API key for each variable in missing_keys or invalid_keys, '
            'not a key issued by Swarm. Avoid placeholders and login tokens. This demo does not read Studio Keychain or CLI logins.'
        )
    if help_text:
        report['setup_help'] = help_text
    if expected_policy is not None:
        report['policy_matches'] = report.get('policy_fingerprint') == expected_policy
    report['ready'] = (report.get('policy_matches', True) and not missing and not report['missing_keys']
                       and not report['invalid_keys'] and report['providers'] == 'valid'
                       and report.get('studio') != 'missing')
    return report


def add_provider_options(parser):
    add_source_options(parser)
    parser.add_argument('--providers', type=Path, action='append', help='Absolute path to a Studio export')
    parser.add_argument('--expect-policy', action='append', help='Expected policy_fingerprint from --preflight')


def provider_options(parser, args, *, execute):
    if args.providers and (len(args.providers) != 1 or not args.providers[0].is_absolute() or '..' in args.providers[0].parts):
        parser.error('specify one absolute --providers path without parent traversal')
    if args.expect_policy and (len(args.expect_policy) != 1 or not re.fullmatch('[a-f0-9]{64}', args.expect_policy[0])):
        parser.error('expected one policy_fingerprint from --preflight')
    sources = selected_sources(parser, args)
    if execute and sources and not args.expect_policy:
        parser.error('selecting official keys requires --expect-policy from --preflight')
    if execute and args.providers and not args.expect_policy:
        parser.error('using a Studio export requires --expect-policy from --preflight')
    return args.providers[0] if args.providers else None, args.expect_policy[0] if args.expect_policy else None, sources


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--preflight', action='store_true', help='Check local inputs only, without model requests')
    mode.add_argument('--execute', action='store_true', help='Run a live demo that can consume provider quota')
    parser.add_argument('--bin')
    parser.add_argument('--output', type=Path)
    add_provider_options(parser)
    parser.add_argument('--entry', choices=['cli', 'studio', 'orca', 't3', 'repair'], default='cli')
    parser.add_argument('--studio-dir', type=Path)
    parser.add_argument('--question', action='store_true', help='Studio only: one bounded side question')
    args = parser.parse_args(argv)
    if not __debug__:
        parser.error('assertions required')
    if args.execute != (args.output is not None):
        parser.error('use --output only with --execute; a fresh output directory is required')
    if args.entry != 'studio' and (args.question or args.studio_dir is not None):
        parser.error('--studio-dir and --question require --entry studio')
    provider_file, expected_policy, sources = provider_options(parser, args, execute=args.execute)
    try:
        exe = binary(args.bin)
    except (SystemExit, OSError, RuntimeError):
        exe = None
    report = preflight(exe, args.entry, args.studio_dir, args.question,
                       provider_file=provider_file, expected_policy=expected_policy, key_sources=sources)
    print(json.dumps(report, indent=2), flush=True)
    if not report['ready']:
        return 1
    if args.execute:
        try:
            exercise(exe, args.output.resolve(), entry=args.entry, studio=args.studio_dir,
                     question=args.question, pin=report, provider_file=provider_file)
        except ProviderConfigError as exc:
            print(str(exc), file=sys.stderr)
            return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
