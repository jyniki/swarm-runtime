"""Exercise the offline gate with simulated clocks; no SSH, systemd or inference."""

import ast
import json
import fixture
import os
from copy import deepcopy
from contextlib import contextmanager, redirect_stdout
import hashlib
import io
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import managed_live as live
import model_chain_orca as orca


SECOND = 10**9


class OfflineTests(unittest.TestCase):
    def test_provider_protocols_and_official_key_scope(self):
        config = dict(controller='https://gateway.example/v1', controller_model='labs/planner',
                      worker='https://api.deepseek.com/anthropic', worker_model='deepseek/work',
                      controller_protocol='responses', worker_protocol='messages')
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            path = home / 'providers.json'

            def read(values, **sources):
                path.write_text(json.dumps(values))
                return fixture.demo_providers(home, provider_file=path, check_keys=False, key_sources=sources)[0]

            self.assertEqual(read(config, worker='DEEPSEEK_API_KEY'), config)
            for source in ('OPENAI_API_KEY', 'DEEPSEEK_API_KEY'):
                with self.assertRaises(ValueError):
                    read(config, controller=source)
            for endpoint in ('http://127.0.0.1:8080/anthropic', 'http://[::1]:8080/anthropic/'):
                local = dict(config, worker=endpoint)
                self.assertEqual(read(local), local)
                with self.assertRaises(ValueError):
                    read(local, worker='DEEPSEEK_API_KEY')
            for endpoint in ('https://api.deepseek.com/v1', 'https://api.deepseek.com.invalid/anthropic',
                             'https://api.deepseek.com/anthropic/extra', 'http://127.0.0.1:8080/v1',
                             'http://127.0.0.1:8080/anthropic?query', 'http://localhost.invalid/anthropic'):
                with self.assertRaises(ValueError):
                    read(dict(config, worker=endpoint))
            for change in (dict(worker_model='other/work'), dict(worker_protocol='unknown'),
                           dict(controller_protocol='chat/completions'), dict(controller_protocol='messages')):
                with self.assertRaises(ValueError):
                    read(dict(config, **change))
            for protocol in ('responses', 'chat/completions'):
                configured = dict(config, worker='https://worker.example/v1', worker_protocol=protocol)
                self.assertEqual(read(configured), configured)
                with self.assertRaises(ValueError):
                    read({k: v for k, v in configured.items() if not k.endswith('_protocol')})

    def test_official_source_is_selected_only_on_the_peer(self):
        flags = ['--controller-key-env', 'DEEPSEEK_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY']
        args = ['--host', 'demo', '--release', 'abc1234', '--node-version', 'v26.15.0', '--peer-sha256', 'a'*64]
        with patch.dict(os.environ, DEEPSEEK_API_KEY='LOCAL_SENTINEL'), redirect_stdout(io.StringIO()), \
                patch.object(live.subprocess, 'check_output', return_value='{}') as ssh:
            live.main(args + flags)
            program = ssh.call_args.kwargs['input']
            self.assertNotIn('LOCAL_SENTINEL', program)
            self.assertNotIn('DEEPSEEK_API_KEY', ssh.call_args.kwargs['env'])
            with self.assertRaisesRegex(RuntimeError, 'source'):
                live.main(args + flags, candidate=dict(head='abc1234'+'0'*33, linux='a'*64, key_sources={}))
            self.assertEqual(ssh.call_count, 1)
        params = ast.literal_eval(program.splitlines()[0].split('=', 1)[1])
        self.assertEqual(params[-3], dict(controller='DEEPSEEK_API_KEY', worker='DEEPSEEK_API_KEY'))
        unit = {}
        exec(params[-2], unit)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            config = root/'.config/swarm/providers.json'
            config.parent.mkdir(parents=True)
            config.write_text(json.dumps(dict(controller='https://api.deepseek.com/v1', worker='https://api.deepseek.com/v1',
                                             controller_model='deepseek/code', worker_model='deepseek/work',
                                             controller_protocol='responses', worker_protocol='chat/completions')))
            with patch.dict(os.environ, DEEPSEEK_API_KEY='PEER_SENTINEL', SWARM_CONTROLLER_KEY='other'):
                self.assertEqual(unit['demo_providers'](root, key_sources=params[-3])[1], {'DEEPSEEK_API_KEY':'PEER_SENTINEL'})
                config.write_text(config.read_text().replace('api.deepseek.com','demo.invalid'))
                with self.assertRaises(ValueError):
                    unit['demo_providers'](root, key_sources=params[-3])

    def test_missing_tools_and_node_mismatch_do_not_return_raw_versions(self):
        outputs = ['PRIVATE_VERSION', FileNotFoundError(), '', 'git version 2.34.1']
        with patch.object(live.subprocess, 'check_output', side_effect=outputs):
            tools, errors = live.inspect_tools('v26.15.0')
        self.assertEqual(tools, {'git': 'git version 2.34.1'})
        self.assertEqual(errors, {'node': 'version_mismatch', 'codex': 'missing', 'jcode': 'unavailable'})

    def test_configuration_drift_between_preflight_and_start_never_dispatches(self):
        exe = Path(live.__file__)
        digest = hashlib.sha256(exe.read_bytes()).hexdigest()
        for cause in ('removed', 'replaced'):
            with self.subTest(cause=cause), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)/'service'
                root.mkdir()
                initial = dict(providers='valid', missing_keys=[], invalid_keys=[], policy_fingerprint='original')
                def prepare(*args, **kwargs):
                    if cause == 'removed':
                        raise live.ProviderConfigError('PRIVATE_DETAILS')
                    return None, None, {}, {'policy_fingerprint': 'different'}

                def acknowledge(predicate, timeout):
                    raw = (root/'blocked.json').read_text()
                    self.assertNotIn('PRIVATE_DETAILS', raw)
                    self.assertEqual(json.loads(raw)['providers'], 'changed')
                    self.assertEqual(json.loads(raw)['generation_requests'], 0)
                    (root/'stop').touch()
                    self.assertTrue(predicate())

                with patch.object(live, 'inspect_tools', return_value=({}, {})), \
                     patch.object(live, 'provider_readiness', return_value=initial), \
                     patch.object(live, 'wait_for', side_effect=acknowledge) as ack, \
                     patch.object(live, 'coordinator') as coordinator:
                    live.host_service(root, exe, digest, prepare, 90, False, {}, 'v26.15.0')
                    ack.assert_called_once()
                    coordinator.assert_not_called()
                self.assertFalse(root.exists())

    def test_blocked_preflight_returns_diagnostic_without_starting_a_run(self):
        args = ['--host', 'demo', '--release', 'abc1234', '--node-version', 'v26.15.0', '--peer-sha256', 'a'*64]
        blocked = dict(check='managed-preflight', ready=False, providers='missing', cleanup=True,
                       generation_requests=0, runs=0, sha256='a'*64)
        output = io.StringIO()
        with redirect_stdout(output), patch.object(live.subprocess, 'check_output', return_value=json.dumps(blocked)) as ssh:
            with self.assertRaises(SystemExit) as failure:
                live.main(args)
        self.assertEqual(failure.exception.code, 1)
        self.assertEqual(json.loads(output.getvalue()), blocked)
        self.assertEqual(ssh.call_count, 1)

    def test_provider_keys_stay_on_their_host(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            path = home/'.config/swarm/providers.json'
            path.parent.mkdir(parents=True)
            providers = dict.fromkeys(('worker', 'controller'), 'https://example.invalid/v1')
            keys = {f'SWARM_{role.upper()}_KEY': 'PRIVATE_SENTINEL' for role in providers}
            incomplete = providers.copy()
            providers.update(worker_model='acme/org/worker', controller_model='labs/planner',
                             controller_protocol='responses', worker_protocol='chat/completions')
            path.write_text(json.dumps(providers))
            path.chmod(0o600)
            with patch.dict(os.environ, {'PATH': os.environ['PATH']}, clear=True):
                with self.assertRaises(ValueError):
                    fixture.demo_providers(home)
                os.environ.update(keys, SWARM_CLASSIFIER_KEY='PRIVATE_SENTINEL')
                endpoints, local = fixture.demo_providers(home)
                self.assertEqual(providers, endpoints)
                self.assertEqual(keys, local)
                for env in (fixture.git_env(live=True), fixture.without_provider_keys()):
                    self.assertFalse(set(keys) & set(env))
                    self.assertNotIn('SWARM_CLASSIFIER_KEY', env)
                self.assertNotIn('PRIVATE_SENTINEL', path.read_text())
                path.chmod(0o620)
                with self.assertRaisesRegex(ValueError, 'host-owned'):
                    fixture.demo_providers(home)
                path.chmod(0o600)
                for bad in [json.dumps(dict(providers, keys={})), json.dumps(incomplete),
                            json.dumps(dict(providers, classifier='https://old.invalid/v1', classifier_model='demo/rank')),
                            json.dumps(providers)[:-1] + ',"worker_model":"acme/replaced"}',
                            json.dumps(dict(providers, worker_model='gRoUp/local')),
                            json.dumps(dict(providers, worker_model='UNKNOWN/local'))]:
                    path.write_text(bad)
                    with self.assertRaises(ValueError):
                        fixture.demo_providers(home)

    def test_restart_does_not_count_as_uninterrupted_delivery(self):
        first = dict(run='r', instance='i', ready_ns=SECOND)
        row = dict(run='r', runtime=dict(instance='i', coordinator=dict(boot_id='second')),
                   state='ready', clock_stable=True, elapsed_ns=80*SECOND,
                   plan_end_ns=4*SECOND, first_worker_ns=5*SECOND, second_worker_ns=6*SECOND,
                   last_end_ns=78*SECOND, verified=True, parallel=True, requests_after=6,
                   evidence=dict(calls=[{}]*6), restart=dict(prior_boot='first', requests_before=5,
                   calls_before=5), duplicate_suppressed=True, original_clean=True,
                   checks_replayed=True, cleanup=True)
        with patch.object(live, 'routes_verified', return_value=True):
            self.assertFalse(live.assess_offline(row, first, 2*SECOND, 54*SECOND, 54, 1))
            self.assertTrue(live.assess_restart(row))
            self.assertFalse(live.assess_restart(dict(row, requests_after=12)))
            self.assertFalse(live.assess_restart(dict(row, restart=dict(row["restart"], requests_before=4))))
            self.assertFalse(live.assess_restart(dict(row, restart=None)))
            row['second_worker_ns'] = 57*SECOND
            live.assess_offline(row, first, 2*SECOND, 54*SECOND, 54, 1)
            self.assertFalse(live.assess_restart(row))

    def test_restart_must_preserve_work_before_approval(self):
        prior = dict(state='waiting', id='demo', event_cursor=9, inference_requests=10,
                     request=dict(project='demo', goal='synthetic'),
                     attempts=[dict(kind=k, id=str(i), status='done')
                               for i, k in enumerate(('plan', 'worker', 'worker'))],
                     goal=dict(autonomy='L2', attempts_used=3, decisions=[
                         dict(task='@integration', status='pending', id='decision')]))
        original = dict(inspect=prior, events=[dict(seq=9)], evidence=dict(
            calls=[dict(attempt_index=i) for i in (1, 2, 3)]))
        for fault in ('attempt', 'cursor', 'approval', 'requests', 'calls', 'events', None):
            with self.subTest(fault=fault):
                restored = deepcopy(original)
                row = restored['inspect']
                if fault == 'attempt':
                    row['attempts'][1]['id'] = 'replacement'
                if fault == 'cursor':
                    row['event_cursor'] += 1
                if fault == 'approval':
                    row['goal']['decisions'][0]['id'] = 'replacement'
                if fault == 'requests':
                    row['inference_requests'] += 1
                if fault == 'calls':
                    restored['evidence']['calls'].pop()
                if fault == 'events':
                    restored['events'][0]['seq'] += 1
                writes = []

                def ctl(op, *args):
                    if op == 'decide':
                        writes.append(args)
                        return
                    return restored[op]

                with patch.object(live, 'GOAL', 'synthetic', create=True):
                    if fault:
                        with self.assertRaises(AssertionError):
                            live.resume_milestone('demo', original, ctl)
                        self.assertFalse(writes)
                    else:
                        live.resume_milestone('demo', original, ctl)
                        self.assertEqual(writes, [('demo', 'decision', 'approve', '--key', 'demo-approval')])

    def test_restart_rejects_identity_drift_and_same_boot(self):
        ready = dict(instance='one', coordinator=dict(owner='local', generation=1, boot_id='a'))
        for changes in [dict(instance='two'), dict(owner='standby'), dict(generation=2), dict(boot_id='a')]:
            after = deepcopy(ready)
            after['coordinator']['boot_id'] = 'b'
            if 'instance' in changes:
                after.update(changes)
            else:
                after['coordinator'].update(changes)
            with self.assertRaises(AssertionError):
                live.verify_restart(ready, after)

    def test_incomplete_stream_is_not_offline_delivery(self):
        policy = dict(policy_fingerprint="p", provider_version="native/7", classifier="swarm/task-v2",
                      controller=dict(agent="codex", provider="o", protocol="responses", expected_model="o/nested/c"),
                      worker=dict(agent="jcode", provider="deepseek", protocol="chat/completions", expected_model="deepseek/w"))
        kinds = ["plan", "worker", "worker", "integration", "review"]
        calls = []
        for i in (1, 2, 3, 5):
            role = "worker" if kinds[i-1] == "worker" else "controller"
            model = policy[role]["expected_model"]
            calls.append(dict(kind=role, attempt_index=i, http_status=200, policy_fingerprint="p", node="local",
                              turn=1, request_index=1, effort_reason="bounded", target_effort="low", sent_effort="low",
                              mapped_effort="low", reported_effort="unknown", reasoning_tokens=None, effort_issue="none", evidence_source="sent",
                              effective_effort="unknown", agent=policy[role]["agent"], provider=policy[role]["provider"],
                              protocol=policy[role]["protocol"], requested_model=model, sent_model=model, served_model=model.split("/", 1)[1]))
        report = dict(runtime=dict(policy=policy), run="r", attempts=[dict(kind=k, node="local") for k in kinds],
                      evidence=dict(schema="swarm/6", run_id="r", calls=calls))
        self.assertTrue(live.routes_verified(report))
        for protocol in ('responses', 'messages', 'unknown', 'other'):
            changed = deepcopy(report)
            changed['runtime']['policy']['worker']['protocol'] = protocol
            self.assertFalse(live.routes_verified(changed))
            for call in changed['evidence']['calls']:
                if call['kind'] == 'worker':
                    call['protocol'] = protocol
            self.assertEqual(live.routes_verified(changed), protocol in ('responses', 'messages'))
        for update in (dict(classifier="remote/ranker"), dict(provider_version="native/6"), dict(classifier_configured=True)):
            self.assertFalse(live.routes_verified(dict(report, runtime=dict(policy=dict(policy, **update)))))
        for change in (dict(effective_effort="auto"), dict(effort_reason="arbitrary"), dict(classifier_status=429), dict(turn=2), dict(request_index=3),
                       dict(turn=True), dict(request_index=True), dict(attempt_index=True),
                       dict(effort_reason="acceptance"), dict(target_effort="medium"), dict(sent_effort="high")):
            with self.subTest(change=change):
                altered = deepcopy(report)
                altered["evidence"]["calls"][0].update(change)
                self.assertFalse(live.routes_verified(altered))
        calls[1].update(target_effort="medium", sent_effort="high", mapped_effort="high", effort_reason="acceptance")
        calls.insert(2, dict(calls[1], request_index=2, effective_effort="low", evidence_source="conflict"))
        self.assertTrue(live.routes_verified(report))
        calls[2].update(target_effort="high", effort_reason="cross_file")
        self.assertFalse(live.routes_verified(report))
        calls[1].update(target_effort="high", effort_reason="dependencies")
        self.assertFalse(live.routes_verified(report))
        calls.pop(2)
        calls[0]["served_model"] = "c"
        self.assertFalse(live.routes_verified(report))
        calls[0]["served_model"] = "o/nested/c"
        self.assertTrue(live.routes_verified(report))
        calls[0]["failure"] = "response_incomplete"
        self.assertFalse(live.routes_verified(report))

    def test_orca_observes_slow_planning_without_resubmission(self):
        rows = iter([dict(id="one", state="running"), dict(id="one", state="ready")])
        def inspect(*args):
            self.assertEqual(args, ("inspect", "one"))
            return next(rows)
        with patch.object(orca.time, "monotonic", side_effect=[0, 1, 68]), patch.object(orca.time, "sleep"):
            self.assertEqual(orca.observe_delivery(inspect, "one")["state"], "ready")
        with patch.object(orca.time, "monotonic", side_effect=[0, 230]):
            with self.assertRaises(TimeoutError):
                orca.observe_delivery(inspect, "one")

    def test_orca_rechecks_only_an_identified_synthetic_block(self):
        row = dict(id='one', state='blocked', model_failure='rate_limited')
        def inspect(*args):
            return row
        with self.assertRaises(RuntimeError):
            orca.observe_delivery(inspect, 'one')
        self.assertEqual(orca.observe_delivery(inspect, 'one', allow_blocked=True), row)
        with self.assertRaises(RuntimeError):
            orca.observe_delivery(inspect, 'other', allow_blocked=True)
        del row['model_failure']
        with self.assertRaises(RuntimeError):
            orca.observe_delivery(inspect, 'one', allow_blocked=True)

    def test_blocked_host_waits_for_the_same_attempts_to_settle(self):
        running = dict(id='one', state='blocked', model_failure='quota_exhausted',
                       attempts=[dict(id='a', status='failed'), dict(id='b', status='running')])
        settled = deepcopy(running)
        settled['attempts'][1]['status'] = 'failed'
        changed = deepcopy(settled)
        changed['attempts'][1]['id'] = 'replacement'
        overwritten = deepcopy(settled)
        overwritten['attempts'][0]['status'] = 'done'
        extra = deepcopy(settled)
        extra['attempts'].append(dict(id='c', status='failed'))
        for last in (settled, changed, overwritten, extra):
            rows = iter([running, last])
            def inspect(*args):
                self.assertEqual(args, ('inspect', 'one'))
                return next(rows)
            with patch.object(orca.time, 'sleep'):
                if last is settled:
                    self.assertEqual(orca.observe_delivery(inspect, 'one', allow_blocked=True), settled)
                else:
                    with self.assertRaises(RuntimeError):
                        orca.observe_delivery(inspect, 'one', allow_blocked=True)

    def test_generated_harness_watchdog(self):
        # Run the actual script sent to the transient service with a fake Runtime.
        argv = ["managed_live.py", "--host", "demo", "--release", "abcdef1",
                "--node-version", "v26.15.0", "--peer-sha256", "a" * 64,
                "--offline-seconds", "300"]
        with patch.object(live.sys, "argv", argv), redirect_stdout(io.StringIO()), patch.object(
            live.subprocess, "check_output", return_value="{}"
        ) as ssh:
            live.main()
        program = ssh.call_args.kwargs["input"]
        params = ast.literal_eval(program.splitlines()[0].split("=", 1)[1])
        self.assertEqual((params[0], params[-1]), ("preflight", 300))
        with tempfile.TemporaryDirectory() as folder:
            subprocess.run([sys.executable, '-I', '-B', '-S', '-'], cwd=folder, text=True, check=True, timeout=10,
                           input="__name__ = 'probe'\n" + program + '''
verify_demo_writes([dict(result=dict(files=[name], jcode_write_calls=1)) for name in ('intervals.py','serialize.py')])
try:
    verify_evidence({}, {'calls': []})
except AssertionError:
    pass
else:
    raise AssertionError('accepted missing receipts')
unit = {}
exec(DRILL[-2], unit)
assert unit['VERIFY'] == VERIFY and all(callable(unit[name]) for name in ('prepare', 'coordinator', 'host_service'))
''')
        harness = {}
        exec(params[-2], harness)
        watchdog, hard = live.lifetimes(300)
        self.assertGreater(hard, watchdog + 35)
        for window in (54, 120):
            self.assertGreater(live.lifetimes(window)[0], 210)
        with self.assertRaises(ValueError):
            live.lifetimes(86400)

        def prepare(*args, key_sources):
            def health(cmd):
                self.assertEqual(cmd, "health")
                return dict(protocol="swarm/6", instance="demo", coordinator={"generation": 1})

            return health, None, {"SWARM_ADDR": "127.0.0.1:1"}, {"policy_fingerprint": "demo"}

        @contextmanager
        def coordinator(*args):
            yield None

        harness["coordinator"] = coordinator

        exe = Path(live.__file__)
        digest = hashlib.sha256(exe.read_bytes()).hexdigest()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "unit"
            root.mkdir()

            def tick(seconds):
                nonlocal now
                now += 1
                if now == 301:
                    self.assertTrue((root / "ready.json").exists())
                    self.assertTrue((root / "clock-changed").exists())

            now = 0
            with patch.object(live.subprocess, "check_output", return_value="demo"), patch.object(
                live.time, "monotonic", side_effect=lambda: now
            ), patch.object(live.time, "sleep", side_effect=tick), self.assertRaises(TimeoutError):
                # A transient change that has reversed by the time the client reconnects.
                harness["clock_offset"] = lambda: SECOND if now == 20 else 0
                harness["inspect_tools"] = lambda *_: ({}, {})
                harness["provider_readiness"] = lambda *_: dict(providers='valid', missing_keys=[], invalid_keys=[],
                                                               policy_fingerprint='demo')
                harness["host_service"](root, exe, digest, prepare, watchdog, False, {}, "v26.15.0")
            self.assertGreater(now, 300)
            self.assertLess(now, hard)
            self.assertFalse(root.exists())

    def test_window_is_not_extended_by_reconnect_or_late_delivery(self):
        first = dict(run="r", instance="i", ready_ns=SECOND)

        def assess(window=54, retry=0, duration=None, **changes):
            row = dict(
                run="r", runtime={"instance": "i"}, state="ready", clock_stable=True,
                elapsed_ns=(window + 10) * SECOND, plan_end_ns=4 * SECOND,
                first_worker_ns=5 * SECOND, second_worker_ns=6 * SECOND, last_end_ns=52 * SECOND, verified=True,
                duplicate_suppressed=True, original_clean=True, checks_replayed=True, cleanup=True,
            )
            row.update(changes)
            with patch.object(live, "routes_verified", return_value=True):
                return live.assess_offline(
                    row, first, 2 * SECOND, (duration or window) * SECOND, window, retry
                )

        for window in (54, 120, 300):
            self.assertTrue(assess(window))
        self.assertFalse(assess(last_end_ns=57 * SECOND, duration=60))
        self.assertFalse(assess(retry=1))
        self.assertFalse(assess(first_worker_ns=3 * SECOND))
        self.assertFalse(assess(clock_stable=False))
        self.assertFalse(assess(elapsed_ns=5 * SECOND))
        self.assertFalse(assess(duplicate_suppressed=False))
        with self.assertRaises(AssertionError):
            assess(run="other")
        with self.assertRaises(AssertionError):
            assess(runtime={"instance": "other"})


if __name__ == "__main__":
    unittest.main()
