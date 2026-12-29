"""Exercise negative evidence paths without network or model calls."""
from copy import deepcopy
from contextlib import contextmanager, redirect_stderr, redirect_stdout
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

import route_fixture
from fixture import worker_overlap_ns
import live
import dual_node
import managed_live
import stability_gate as gate

from dual_node import attempt_summary, verify_live
from interval_demo import VERIFY, check_failure, verify_routes
from stability_gate import evaluate


class LivePreflightTests(unittest.TestCase):
    def setUp(self):
        self.home = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        self.providers = self.home / '.config/swarm/providers.json'
        self.out = self.home / 'unused'
        self.env = self.enterContext(patch.dict(os.environ, {'HOME': str(self.home), 'PATH': ''}, clear=True))
        self.exercise = self.enterContext(patch.object(live, 'exercise', side_effect=AssertionError('unexpected dispatch')))

    def invoke(self, *args):
        output = io.StringIO()
        with redirect_stdout(output):
            code = live.main(list(args))
        self.assertNotIn('PRIVATE_SENTINEL', output.getvalue())
        self.assertNotIn(str(self.home), output.getvalue())
        self.assertFalse(self.out.exists())
        self.exercise.assert_not_called()
        return code, json.loads(output.getvalue())

    def test_missing_requirements_reported_together_and_execute_stops_before_gateway(self):
        exe = str(self.home / 'missing')
        for args in [('--preflight',), ('--execute', '--output', str(self.out))]:
            code, result = self.invoke(*args, '--bin', exe, '--entry', 'studio', '--question')
            self.assertNotEqual(0, code)
            self.assertFalse(result['ready'])
            self.assertEqual(result['limits']['max_inference_requests'], 20)
            self.assertEqual(set(result['missing_tools']), {'git','codex','jcode','swift','swarmctl'})
            self.assertEqual(result['providers'], 'missing')
            self.assertEqual(result['studio'], 'missing')
            self.assertCountEqual(result['missing_keys'], ['SWARM_CONTROLLER_KEY', 'SWARM_WORKER_KEY'])

    def test_preflight_distinguishes_provider_credentials_from_connection_settings(self):
        self.env.update(OPENAI_API_KEY='PRIVATE_SENTINEL', DEEPSEEK_API_KEY='PRIVATE_SENTINEL')
        _, missing = self.invoke('--preflight')
        tips = missing['setup_help']
        self.assertIn('--providers', tips['connection'])
        self.assertIn('API key', tips['credentials'])
        self.assertEqual(set(missing['missing_keys']), {'SWARM_CONTROLLER_KEY','SWARM_WORKER_KEY'})
        self.env.update(SWARM_CONTROLLER_KEY='PRIVATE_SENTINEL', SWARM_WORKER_KEY='PRIVATE_SENTINEL')
        _, explicit = self.invoke('--preflight', '--providers', str(self.home/'PRIVATE_SENTINEL.json'))
        self.assertNotIn('credentials', explicit['setup_help'])
        self.assertNotIn('~/', explicit['setup_help']['connection'])
        self.providers.parent.mkdir(parents=True)
        self.providers.write_text(json.dumps(route_fixture.endpoints('https://example.invalid/v1')))
        self.providers.chmod(0o600)
        self.env.pop('SWARM_WORKER_KEY')
        with patch.object(live, 'binary', return_value=Path(__file__)), patch.object(live, 'offline_route', return_value=('valid', 'a'*64)):
            _, keys = self.invoke('--preflight')
            self.assertEqual(set(keys['setup_help']), {'credentials'})
            self.assertEqual(keys['missing_keys'], ['SWARM_WORKER_KEY'])

    def test_preflight_rejects_legacy_file_and_bad_key_without_disclosing_input(self):
        self.providers.parent.mkdir(parents=True)
        self.providers.write_text('{"classifier":"PRIVATE_SENTINEL"}')
        self.env.update(SWARM_WORKER_KEY='PRIVATE_SENTINEL\n', SWARM_CONTROLLER_KEY='PRIVATE_SENTINEL')
        code, result = self.invoke('--preflight', '--entry', 'repair')
        self.assertNotEqual(code, 0)
        self.assertEqual(result['providers'], 'invalid')
        self.assertEqual(result['invalid_keys'], ['SWARM_WORKER_KEY'])
        self.assertEqual(result['limits']['max_inference_requests'], 28)

    def test_invalid_input_stops_even_with_matching_policy(self):
        self.providers.parent.mkdir(parents=True)
        self.providers.write_text(json.dumps(route_fixture.endpoints('https://example.invalid/v1')))
        self.providers.chmod(0o600)
        with patch.object(live, 'binary', return_value=Path(__file__)), patch.object(live.shutil, 'which', return_value='ok'), \
             patch.object(live, 'offline_route', return_value=('valid', 'a'*64)):
            for value in ('Dummy', 'placeholder', 'UNUSED', 'none', 'not-needed', 'empty', 'local', 'gateway',
                          'eyJPRIVATE_SENTINEL', 'header.payload.signature', 'bad key', 'x'*16385):
                self.env.update(SWARM_CONTROLLER_KEY=value, SWARM_WORKER_KEY='demo.key_2-3+=')
                code, report = self.invoke('--execute', '--output', str(self.out), '--expect-policy', 'a'*64)
                self.assertNotEqual(code, 0)
                self.assertEqual(report['invalid_keys'], ['SWARM_CONTROLLER_KEY'])
                self.assertEqual(report['missing_keys'], [])
                self.assertFalse(report['ready'])
                self.assertEqual(report['runs'], 0)
                self.assertEqual(report['model_requests'], 0)

    def test_explicit_official_keys_are_bound_to_each_address_and_model(self):
        from fixture import demo_providers, git_env
        self.providers.parent.mkdir(parents=True)
        config = dict(controller='https://api.openai.com/v1/', controller_model='openai/code',
                      worker='https://api.deepseek.com/v1', worker_model='deepseek/work',
                      controller_protocol='responses', worker_protocol='chat/completions')
        self.providers.write_text(json.dumps(config))
        self.providers.chmod(0o600)
        flags = ['--controller-key-env', 'OPENAI_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY']
        self.env.update(OPENAI_API_KEY='PRIVATE_SENTINEL', DEEPSEEK_API_KEY='PRIVATE_SENTINEL_2',
                        SWARM_CONTROLLER_KEY='wrong', SWARM_WORKER_KEY='wrong')
        with patch.object(live, 'binary', return_value=Path(__file__)), patch.object(live.shutil, 'which', return_value='ok'), \
             patch.object(live, 'offline_route', return_value=('valid', 'a'*64)):
            code, report = self.invoke('--preflight', *flags)
            self.assertEqual(0, code)
            sources = report['key_sources']
            self.assertEqual(sources, dict(controller='OPENAI_API_KEY', worker='DEEPSEEK_API_KEY'))
            _, keys = demo_providers(self.home, key_sources=sources)
            self.assertEqual(keys, dict(OPENAI_API_KEY='PRIVATE_SENTINEL', DEEPSEEK_API_KEY='PRIVATE_SENTINEL_2'))
            self.assertFalse(set(git_env(live=True)) & (set(keys) | set(sources.values())))
            for change in [dict(worker='https://api.deepseek.com.invalid/v1'), dict(controller_model='other/code'),
                           dict(controller='https://api.openai.com/v1/extra'), dict(worker_model='DeepSeek/work')]:
                self.providers.write_text(json.dumps(config | change))
                code, failed = self.invoke('--execute', '--expect-policy', 'a'*64, '--output', str(self.out), *flags)
                self.assertNotEqual(0, code)
                self.assertFalse(failed['ready'])
                with self.assertRaises(ValueError):
                    demo_providers(self.home, key_sources=sources)
            self.providers.write_text(json.dumps(config | dict(controller=config['worker'], controller_model='deepseek/code')))
            _, shared = self.invoke('--preflight', '--controller-key-env', 'DEEPSEEK_API_KEY', *flags[2:])
            self.assertTrue(shared['ready'])
            self.env.pop('DEEPSEEK_API_KEY')
            _, missing = self.invoke('--preflight', '--controller-key-env', 'DEEPSEEK_API_KEY', *flags[2:])
            self.assertEqual(missing['missing_keys'], ['DEEPSEEK_API_KEY'])
            self.assertFalse(missing['ready'])

    def test_live_service_preserves_explicit_selection_only_for_the_coordinator(self):
        exe = Path(__file__)
        sources = dict(controller='DEEPSEEK_API_KEY', worker='DEEPSEEK_API_KEY')
        pin = dict(binary_sha256=gate.digest(exe), policy_fingerprint='a'*64, key_sources=sources)
        env = {'DEEPSEEK_API_KEY':'PRIVATE_SENTINEL', 'SWARM_ADDR':'127.0.0.1:1'}
        with patch.object(live, 'prepare', return_value=(None, None, env, pin)), patch.object(live, 'coordinator') as start:
            with live.service(exe, self.home, None, pin=pin) as (_, _, client, _):
                self.assertEqual(client, {'SWARM_ADDR':'127.0.0.1:1'})
            start.assert_called_once_with(exe, self.home, env, ['--controller-key-env', 'DEEPSEEK_API_KEY',
                                                               '--worker-key-env', 'DEEPSEEK_API_KEY'])

    def test_explicit_key_flags_are_closed_and_require_pinned_execution(self):
        for flags in [['--preflight', '--worker-key-env', 'PRIVATE_SENTINEL'],
                      ['--preflight', '--controller-key-env', 'SWARM_WORKER_KEY'],
                      ['--preflight', '--worker-key-env', 'OPENAI_API_KEY', '--worker-key-env', 'DEEPSEEK_API_KEY'],
                      ['--execute', '--output', str(self.out), '--worker-key-env', 'DEEPSEEK_API_KEY']]:
            with self.subTest(flags=flags), redirect_stderr(io.StringIO()) as errors, self.assertRaises(SystemExit):
                live.main(flags)
            self.assertNotIn('PRIVATE_SENTINEL', errors.getvalue())

    def test_execution_reuses_selected_export_without_printing_its_path(self):
        exported = self.home/'PRIVATE_SENTINEL.json'
        exported.write_text(json.dumps(route_fixture.endpoints('https://example.invalid/v1')))
        exported.chmod(0o600)
        self.env.update(SWARM_CONTROLLER_KEY='PRIVATE_SENTINEL', SWARM_WORKER_KEY='PRIVATE_SENTINEL')
        output = io.StringIO()
        self.exercise.side_effect = None
        with patch.object(live, 'binary', return_value=Path(__file__)), patch.object(live.shutil, 'which', return_value='ok'), \
             patch.object(live, 'offline_route', return_value=('valid', 'a'*64)), redirect_stdout(output):
            code = live.main(['--execute', '--providers', str(exported), '--expect-policy', 'a'*64,
                              '--output', str(self.out)])
        self.assertEqual(code, 0)
        self.exercise.assert_called_once()
        self.assertEqual(self.exercise.call_args.kwargs['provider_file'], exported)
        self.assertNotIn('PRIVATE_SENTINEL', output.getvalue())
        self.assertNotIn(str(self.home), output.getvalue())
        self.assertTrue(json.loads(output.getvalue())['policy_matches'])

    def test_changed_pin_stops_before_coordinator_and_submission(self):
        exe = Path(__file__)
        for key in ['binary_sha256', 'policy_fingerprint']:
            with self.subTest(key=key), tempfile.TemporaryDirectory() as tmp:
                expected = dict(binary_sha256=gate.digest(exe), policy_fingerprint='b'*64)
                stale = dict(expected, **{key: 'f'*64})
                with patch.object(live, 'prepare', return_value=(None, None, {}, expected)), \
                     patch.object(live, 'coordinator', side_effect=AssertionError('coordinator started')):
                    with self.assertRaisesRegex(RuntimeError, 'changed'):
                        with live.service(exe, Path(tmp), None, pin=stale):
                            self.fail('live submission started')

    def test_preflight_rejects_ambiguous_switches(self):
        for args in [[], ['--execute'], ['--preflight','--execute'], ['--preflight','--question'],
                     ['--preflight','--output', str(self.out)], ['--exec','--output',str(self.out)],
                     ['--execute', '--output', str(self.out), '--providers', str(self.providers)],
                     ['--preflight', '--providers', 'relative.json'],
                     ['--preflight', '--providers', '/first', '--providers', '/second'],
                     ['--execute', '--output', str(self.out), '--expect-policy', 'wrong']]:
            with self.subTest(args=args), redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                live.main(args)
        self.exercise.assert_not_called()


class ConfiguredRunTests(unittest.TestCase):
    def test_removed_export_stops_before_startup_without_printing_private_path(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(live, 'coordinator') as start:
            root = Path(tmp)
            with self.assertRaisesRegex(RuntimeError, '^Provider configuration unavailable; repeat preflight$'):
                with live.service(Path(__file__), root, None, provider_file=root/'PRIVATE_SENTINEL.json'):
                    self.fail('unexpected dispatch')
            start.assert_not_called()

    def test_execution_alone_does_not_attest_model_origin(self):
        @contextmanager
        def stopped(exe, root, *args, **kwargs):
            (root/'state').mkdir()
            (root/'state/config.json').write_text('{"max_tasks": 2}')
            row = dict(state='blocked', attempts=[], goal=dict(verified=False))
            replies = dict(run={'id':'demo'}, inspect=row, list=[row], evidence={})
            yield lambda command, *args: replies[command], lambda *args: '', {}, {}

        receipt = {'files': {'summary.json':'unused'}}
        with tempfile.TemporaryDirectory() as tmp, patch.object(live, 'service', stopped), \
             patch.object(gate, 'local_gateway', return_value=receipt), patch.object(gate, 'verify_local_gateway'), \
             redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
            out = Path(tmp)/'result'
            with self.assertRaises(SystemExit):
                live.exercise(Path(__file__), out)
            result = json.loads((out/'evidence.json').read_text())
            self.assertEqual(result['models'], 'configured')
            self.assertEqual(result['model_origin'], 'unverified')
            self.assertFalse(result['verified'])


class GateTests(unittest.TestCase):
    def setUp(self):
        self.enterContext(patch('platform.system', return_value='Darwin'))
        self.enterContext(patch('platform.machine', return_value='arm64'))
        self.probe = self.enterContext(patch.object(route_fixture, 'replay', return_value={
            'passed': True, 'offline_routing': [dict(role=role, case=case, calls=1, requests=1, passed=True, run=role+case,
                    reported_effort={'acceptance': 'low', 'complex_goal': 'high'}.get(case, 'unknown'),
                    effort_issue='unsupported' if case == 'unsupported' else 'none',
                    verification={'acceptance':'conflict', 'bounded':'observed', 'complex_goal':'reported',
                                     'no_report':'sent', 'unsupported':'unsupported'}.get(case, 'sent'))
                for role, case in route_fixture.REPLAY_CASES], 'failures': []}))

    def test_replay_blocks_before_streaming_fault_runs_and_live_submission(self):
        for issue in ('unexpected_inference', 'version_mismatch'):
            self.probe.return_value = dict(passed=False, offline_routing=[{}], failures=[issue])
            with self.subTest(issue=issue), tempfile.TemporaryDirectory() as folder, \
                 patch.object(gate, 'local_tools', return_value={'git':'g'}), \
                 patch.object(gate, 'gateway_control', return_value=self.control()), \
                 patch.object(gate, 'gateway_results', side_effect=AssertionError('faults started')), \
                 patch.object(live, 'service', side_effect=AssertionError('live service started')):
                out = Path(folder)/'result'
                with self.assertRaisesRegex(RuntimeError, 'replay'):
                    live.exercise(Path(__file__), out)
                summary = json.loads((out/'gateway/summary.json').read_text())
                self.assertFalse(summary['passed'])
                self.assertEqual(summary['active'], 'replay.json')
                self.assertEqual(summary['replay']['completed'], 1)
                self.assertEqual(summary['replay']['sha256'], gate.digest(out/'gateway/replay.json'))
                self.assertFalse((out/'gateway/gateway.jsonl').exists())

    def candidate_dir(self, root):
        release = Path(root) / 'release'
        release.mkdir()
        for host in ('darwin-arm64', 'linux-amd64'):
            binary = release / ('swarmctl-' + host)
            binary.write_bytes(host.encode())
            binary.chmod(0o700)
        return str(release)

    def test_report_cannot_modify_candidate(self):
        with tempfile.TemporaryDirectory() as root:
            out = Path(root) / 'report'
            argv = ['gate', '--series', 'gateway', '--candidate', root, '--output', str(out)]
            with patch.object(sys, 'argv', argv), redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                gate.main()
            self.assertEqual(exc.exception.code, 2)
            self.assertFalse(out.exists())

    @staticmethod
    def failed_call(kind, http_status, failure):
        return dict(kind=kind, http_status=http_status, failure=failure, effort_issue='none',
                    reported_effort='unknown', reasoning_tokens=None,
                    mapped_effort='high', sent_effort='high' if http_status else 'unknown',
                    verification='sent' if http_status else 'unknown')

    def limits(self):
        return [dict(fault=code, models='synthetic', gateway='native/8', run=code, state='blocked',
                     verified=False, delivered=False, attempts=[['plan', 'failed']], injected=[code], requests=1,
                     upstream=['gpt-6.3-astra'], failed=['controller'],
                     calls=[self.failed_call('controller', 429, failure)],
                     stopped_once=True, cause_confirmed=True)
                for code, failure in [('insufficient_quota', 'quota_exhausted'), ('rate_limit_exceeded', 'rate_limited')]]

    def test_limits_must_be_verified_before_live_or_remote_execution(self):
        for failure in ('retry', 'lost-code', 'duplicate', 'wrong-version', 'missing', 'reordered'):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as folder:
                rows = self.limits()
                if failure == 'retry':
                    rows[0]['upstream'].append('gpt-6.3-astra')
                elif failure == 'lost-code':
                    rows[1]['calls'][0]['failure'] = 'limit_unspecified'
                elif failure == 'duplicate':
                    rows[1]['run'] = self.fault_rows()[0]['run']
                elif failure == 'wrong-version':
                    rows[0]['gateway'] = 'other'
                elif failure == 'missing':
                    rows.pop()
                else:
                    rows.reverse()
                out = Path(folder)/'report'
                argv = ['gate', '--series', 'hybrid-once', '--candidate', self.candidate_dir(folder), '--output', str(out),
                        '--execute', '--host', 'fixture.invalid', '--node-version', 'v26.15.0']
                pin = dict(head='a'*40, linux='l', mac='native/8', host='darwin-arm64')
                with patch.object(sys, 'argv', argv), patch.object(gate, 'frozen', return_value=pin), \
                     patch.object(gate, 'local_tools', return_value={'git':'g'}), \
                     patch.object(gate, 'gateway_control', return_value=self.control()), \
                     patch.object(gate, 'gateway_results', return_value=self.fault_rows()), \
                     patch.object(gate, 'limit_results', return_value=rows), \
                     patch.object(gate, 'sample', side_effect=AssertionError('unexpected SSH')) as remote, \
                     patch.object(live, 'service', side_effect=AssertionError('unexpected live model')) as service:
                    with self.assertRaisesRegex(RuntimeError, 'limit'):
                        gate.main()
                    with self.assertRaisesRegex(RuntimeError, 'limit'):
                        live.exercise(Path(__file__), Path(folder)/'single')
                    remote.assert_not_called()
                    service.assert_not_called()
                for report in [out, Path(folder)/'single/gateway']:
                    summary = json.loads((report/'summary.json').read_text())
                    self.assertFalse(summary['passed'] or summary['gateway']['passed'])
                    self.assertEqual(summary['gateway']['failed'], [])
                    self.assertTrue(summary['limits']['failed'])
                    self.assertEqual(summary['limits']['sha256'], gate.digest(report/'limits.jsonl'))

    def control(self):
        return dict(status='PASS', models='synthetic', entry='CLI', gateway='native/8', run='control',
                    runs=1, workers=2, integrations=1, turns=4, generation_requests=6, requests=6, delivery_hash='a'*64,
                    worker_overlap_ns=1000)

    def test_worker_overlap_uses_runtime_precision_and_requires_two_active_workers(self):
        def window(start, end):
            return dict(started='2026-01-01T00:00:' + start + 'Z', ended='2026-01-01T00:00:' + end + 'Z')
        first = window('00', '01.1')
        second = window('01.099999999', '02')
        self.assertEqual(worker_overlap_ns([first, second]), 1)
        for batch in ([first], [first, second, second], [first, window('01.1', '02')],
                      [first, window('01.11', '02')], [first, window('01', '00.9')]):
            with self.assertRaises(AssertionError):
                worker_overlap_ns(batch)

    def test_standalone_remote_scripts_are_never_live(self):
        common = ['--host', 'example.invalid', '--release', 'abcdef1', '--peer-sha256', 'a'*64]
        for driver, flags in [(dual_node, ['--bin',sys.executable,'--git','--models','--live']),
                              (managed_live, ['--node-version','v26.15.0','--execute'])]:
            with self.subTest(driver=driver.__name__), patch.object(sys, 'argv', ['probe', *common, *flags]), \
                 patch.object(subprocess, 'check_output', side_effect=AssertionError('unexpected SSH')) as ssh, \
                 redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit) as exc:
                    driver.main()
                self.assertEqual(exc.exception.code, 2)
                ssh.assert_not_called()

    def test_cross_host_requires_verified_native_binary_before_dispatch(self):
        for system, machine, builder, native in [
            ('Darwin', 'arm64', 'linux-amd64', 'darwin-arm64'),
            ('Linux', 'x86_64', 'darwin-arm64', 'linux-amd64'),
            ('Linux', 'x86_64', 'linux-amd64', 'linux-amd64'),
        ]:
            with self.subTest(builder=builder, native=native), patch('platform.system', return_value=system), \
                 patch('platform.machine', return_value=machine):
                self.check_archive(builder, native)

    def check_archive(self, builder, native):
        with tempfile.TemporaryDirectory() as root:
            release = Path(self.candidate_dir(root))
            binary = release / ('swarmctl-' + native)
            binary.write_bytes(native.encode())
            binary.chmod(0o600)
            pin = dict(head='a'*40, linux='l', mac='m', host=builder, checksums_sha256='b'*64)
            pin['mac' if native == 'darwin-arm64' else 'linux'] = gate.digest(binary)
            for mode in ('no-pin', 'bad-pin', 'verify-failed', 'tampered', 'verified'):
                out = Path(root)/mode
                argv = ['gate','--series','gateway','--candidate',str(release),'--output',str(out)]
                if mode != 'no-pin':
                    argv += ['--checksums-sha256', ('c' if mode == 'bad-pin' else 'b')*64]
                def probe(exe):
                    self.assertEqual(exe.read_bytes(), native.encode())
                    self.assertTrue(os.access(exe, os.X_OK))
                    self.assertNotEqual(exe, binary)
                    return self.control()
                binary.write_bytes(b'changed' if mode == 'tampered' else native.encode())
                with self.subTest(mode=mode), patch.object(sys, 'argv', argv), patch.object(gate, 'frozen', return_value=pin.copy()), \
                     patch('release_verify.verify') as verify, patch.object(gate, 'local_tools', return_value={'git':'g'}), \
                     patch.object(gate, 'gateway_control', side_effect=probe) as control, \
                     patch.object(gate, 'gateway_results', return_value=self.fault_rows()), \
                     patch.object(gate, 'limit_results', return_value=self.limits()), redirect_stderr(io.StringIO()):
                    if mode == 'verify-failed':
                        verify.side_effect = ValueError('rebuild mismatch')
                    if mode != 'verified':
                        with self.assertRaisesRegex(SystemExit, '2'):
                            gate.main()
                        control.assert_not_called()
                        self.assertFalse(out.exists())
                        continue
                    with redirect_stdout(io.StringIO()):
                        gate.main()
                    verify.assert_called_once_with(release.resolve(), 'b'*64, native, 'go', gate.ROOT.parent)
                    control.assert_called_once()
                    self.assertFalse(control.call_args.args[0].exists())
                    self.assertFalse(os.access(binary, os.X_OK))
                    report = json.loads((out/'summary.json').read_text())
                    self.assertEqual(report['candidate']['host'], builder)
                    self.assertEqual(report['gateway_host'], native)
                    self.assertTrue(report['passed'])

    def test_archive_and_host_mismatches_stop_before_tools_or_remote(self):
        with tempfile.TemporaryDirectory() as root, patch.object(gate, 'local_tools') as tools, \
             patch.object(gate, 'sample') as remote, patch('release_verify.verify') as verify:
            release = Path(self.candidate_dir(root))
            (release/'swarmctl-darwin-arm64').chmod(0o600)
            out = Path(root)/'report'
            for machine, series, host, checksum in [
                ('arm64', 'gateway', 'darwin-arm64', None),
                ('i386', 'gateway', 'darwin-arm64', 'b'*64),
                ('arm64', 'hybrid', 'linux-amd64', None),
                ('arm64', 'offline', 'linux-amd64', None),
                ('arm64', 'hybrid-once', 'darwin-arm64', 'b'*64),
            ]:
                argv = ['gate', '--candidate', str(release), '--output', str(out), '--series', series]
                if series != 'gateway':
                    argv += ['--host', 'demo', '--execute', '--node-version', 'v22.0.0']
                if checksum:
                    argv += ['--checksums-sha256', checksum]
                with self.subTest(series=series, machine=machine), patch('platform.machine', return_value=machine), \
                     patch.object(sys, 'argv', argv), patch.object(gate, 'frozen', return_value={'host': host}), \
                     redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                    gate.main()
                self.assertEqual(exc.exception.code, 2)
                self.assertFalse(out.exists())
            tools.assert_not_called()
            remote.assert_not_called()
            verify.assert_not_called()

    @patch('platform.system', return_value='Linux')
    @patch('platform.machine', return_value='x86_64')
    def test_standalone_gateway_never_starts_remote_or_billed_series(self, machine, system):
        with tempfile.TemporaryDirectory() as root:
            out = Path(root) / 'report'
            release = self.candidate_dir(root)
            argv = ['gate', '--series', 'gateway', '--candidate', release, '--output', str(out)]
            pin = dict(head='a'*40, linux='l', mac='native/8', host='linux-amd64')
            with patch.object(sys, 'argv', argv), patch.object(gate, 'frozen', return_value=pin), \
                 patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
                 patch.object(gate, 'gateway_control', return_value=self.control()) as control, \
                 patch.object(gate, 'gateway_results', return_value=self.fault_rows()), \
                 patch.object(gate, 'limit_results', return_value=self.limits()), \
                 patch.object(gate, 'sample', side_effect=AssertionError('unexpected remote')) as remote:
                with redirect_stdout(io.StringIO()):
                    gate.main()
                remote.assert_not_called()
                control.assert_called_once_with(Path(release).resolve()/'swarmctl-linux-amd64')
            summary = json.loads((out/'summary.json').read_text())
            self.assertTrue(summary['passed'] and summary['gateway']['passed'])
            self.assertNotIn('active', summary)
            self.assertEqual(summary['request_limit'], 0)
            self.assertEqual(summary['gateway']['control_sha256'], gate.digest(out/'control.json'))
            self.assertTrue(summary['limits']['passed'])
            self.assertEqual(summary['limits']['completed'], 2)
            self.assertEqual(summary['limits']['sha256'], gate.digest(out/'limits.jsonl'))

    def test_local_and_live_flags_do_not_mix(self):
        with tempfile.TemporaryDirectory() as root, patch.object(gate, 'frozen') as frozen:
            argv = ['gate', '--candidate', root, '--output', str(Path(root) / 'report'), '--series']
            for args in [['gateway','--execute'], ['gateway','--host','fixture.invalid'], ['gateway','--node-version','v1'],
                         ['hybrid','--host','fixture.invalid','--node-version','v1'], ['offline','--execute']]:
                with patch.object(sys, 'argv', argv + args), redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                    gate.main()
                self.assertEqual(exc.exception.code, 2)
            frozen.assert_not_called()

    def test_blocked_control_records_failure_without_running_faults_or_live(self):
        import test_model_chain as chain
        run = dict(id='run', state='blocked', reason='PRIVATE', revision=2, model_failure='response_invalid',
                   blocking_attempt='a', attempts=[dict(kind='plan', status='failed', id='a')])
        evidence = dict(run_id='run', state='blocked', calls=[dict(kind='controller', http_status=200, revision=2, attempt_index=1,
                                    failure='response_invalid', request='PRIVATE')])
        def ctl(op, *args):
            return {'inspect': run, 'evidence': evidence}[op]
        def exercise(exe, *, control):
            self.assertTrue(control)
            return chain.verify(ctl, None, None, 'run', {'routing': {'provider_version': 'native/8'}}, 'CLI', [])
        with tempfile.TemporaryDirectory() as folder, patch.object(chain, 'exercise', side_effect=exercise), \
             patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
             patch.object(gate, 'gateway_results', side_effect=AssertionError('faults started')), \
             patch.object(live, 'service', side_effect=AssertionError('live service started')):
            out = Path(folder)/'result'
            with self.assertRaisesRegex(RuntimeError, 'response_invalid'):
                live.exercise(Path(__file__), out, entry='cli')
            report = out/'gateway'
            summary = json.loads((report/'summary.json').read_text())
            self.assertFalse(summary['passed'])
            self.assertEqual(summary['gateway']['completed'], 0)
            data = (report/'control.json').read_text()
            self.assertNotIn('PRIVATE', data)
            self.assertEqual(json.loads(data)['status'], 'BLOCKED')
            self.assertEqual(json.loads(data)['failure'], 'response_invalid')
        evidence['calls'].append(dict(revision=1, failure='quota_exhausted'))
        evidence['calls'].append(dict(revision=2, attempt_index=2, failure='quota_exhausted'))
        self.assertEqual(exercise(None, control=True)['failure'], 'response_invalid')
        for bad in ('quota_exhausted', None, 'PRIVATE'):
            run['model_failure'] = bad
            self.assertEqual(exercise(None, control=True)['failure'], 'unresolved')

    def test_gateway_control_must_match_before_faults(self):
        for change in [dict(gateway='other'), dict(models='live'), dict(run=''), dict(turns=3),
                       dict(worker_overlap_ns=0), dict(worker_overlap_ns=True), dict(worker_overlap_ns=None),
                       dict(generation_requests=5), dict(requests=7), dict(status='FAIL'), dict(delivery_hash='')]:
            with tempfile.TemporaryDirectory() as folder, patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
                 patch.object(gate, 'gateway_control', return_value=dict(self.control(), **change)), \
                 patch.object(gate, 'gateway_results') as faults:
                summary = dict(candidate=dict(host='darwin-arm64'))
                with self.assertRaisesRegex(RuntimeError, 'control'):
                    gate.check_gateway(Path(folder)/'swarmctl', Path(folder), summary, lambda: None, lambda: {})
                faults.assert_not_called()
                self.assertFalse(summary['gateway']['passed'])
                self.assertEqual(summary['active'], 'control.json')

    def test_managed_process_isolated_preflight(self):
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, {'PATH': tmp}):
            root = Path(tmp)
            ssh = root / 'ssh'
            ssh.write_text('''#!/bin/sh
read -r line
case "$line" in
  *preflight*) /bin/cat >/dev/null; echo '{"generation_requests":0}' ;;
  *) exit 9 ;;
esac
''')
            ssh.chmod(0o700)
            flags = ['--host','example.invalid','--release','abcdef1','--peer-sha256','a'*64,'--node-version','v26.15.0']
            result, checksum = gate.sample(root/'probe.json', 'managed', flags, 20)
            self.assertEqual(checksum, gate.digest(root/'probe.json'))
            self.assertEqual(result, {'generation_requests': 0})

    def test_single_remote_series_and_report_drift(self):
        for mode in ('offline-once', 'hybrid-once', 'restart-once', 'changed', 'dirty-peer', 'source-drift'):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                out = root/'report'
                argv = ['gate','--candidate',self.candidate_dir(tmp),'--output',str(out),'--execute','--host','demo',
                        '--node-version','v26.15.0','--series',{'changed':'offline', 'dirty-peer':'hybrid', 'source-drift':'offline-once'}.get(mode,mode)]
                selection = ['--worker-key-env', 'DEEPSEEK_API_KEY']
                argv += selection
                if mode == 'hybrid-once':
                    (root/'Package.swift').touch()
                    argv += ['--studio-dir', str(root)]
                elif mode not in ('changed','dirty-peer'):
                    argv += ['--offline-seconds','120']
                def remote(path, driver, flags, deadline, *, candidate=None, studio=None):
                    self.assertEqual('--restart-at-approval' in flags, mode == 'restart-once')
                    self.assertIn('--worker-key-env', flags)
                    self.assertEqual(flags[flags.index('--worker-key-env')+1], 'DEEPSEEK_API_KEY')
                    if path.name == 'preflight.json':
                        self.assertIsNone(candidate)
                        row = dict(cleanup=True, generation_requests=0, sha256='l', tools={'git':'g'},
                                   key_sources={} if mode=='source-drift' else {'worker':'DEEPSEEK_API_KEY'},
                                   policy={'policy_fingerprint':'p','provider_version':'native/8','classifier':'swarm/task-v3'})
                    elif path.name == 'fixed.json':
                        self.assertEqual(driver, 'dual')
                        self.assertIsNone(candidate)
                        row = dict(passed=True, policy='p', baseline_sha='b'*40, remote_cleanup=True, model_access='coordinator',
                                   routing=dict(policy_fingerprint='p',provider_version='native/8',classifier='swarm/task-v3'),
                                   peer_tools={'git':'g','jcode':'j'}, local_tools={'git':'g'},
                                   key_sources={'worker':'DEEPSEEK_API_KEY'},
                                   local_cleanup=mode != 'dirty-peer', local_sha256='native/8', remote_sha256='l', live=False)
                    else:
                        self.assertEqual(candidate['policy'], 'p')
                        self.assertEqual(candidate['key_sources'], {'worker':'DEEPSEEK_API_KEY'})
                        self.assertEqual(studio, root if mode == 'hybrid-once' else None)
                        self.assertEqual(driver, 'dual' if mode == 'hybrid-once' else 'managed')
                        if mode == 'changed':
                            (out/'limits.jsonl').write_text('changed')
                        row = {'run':'one'}
                    path.write_text(json.dumps(row))
                    return row, gate.digest(path)
                with patch.object(sys, 'argv', argv), redirect_stdout(io.StringIO()), \
                     patch.object(gate, 'frozen', side_effect=lambda _:dict(head='a'*40, linux='l', mac='native/8', host='darwin-arm64')), \
                     patch.object(gate, 'local_tools', return_value={'git':'g'}), \
                     patch.object(gate, 'gateway_control', return_value=self.control()), \
                     patch.object(gate, 'gateway_results', return_value=self.fault_rows()), \
                     patch.object(gate, 'limit_results', return_value=self.limits()), \
                     patch.object(gate, 'sample', side_effect=remote) as samples, \
                     patch.object(gate, 'evaluate', return_value=('one', 6)) as evaluate_sample:
                    if mode == 'changed':
                        with self.assertRaisesRegex(RuntimeError, 'changed evidence'):
                            gate.main()
                    elif mode == 'source-drift':
                        with self.assertRaisesRegex(RuntimeError, 'source'):
                            gate.main()
                        self.assertEqual(samples.call_count, 1)
                        continue
                    elif mode == 'dirty-peer':
                        with self.assertRaisesRegex(RuntimeError, 'fixed'):
                            gate.main()
                        evaluate_sample.assert_not_called()
                        self.assertEqual(samples.call_count, 1)
                        continue
                    else:
                        gate.main()
                    self.assertEqual(samples.call_count, 2)
                    self.assertEqual(evaluate_sample.call_args.kwargs, dict(restart=mode=='restart-once',studio=mode=='hybrid-once'))
                summary = json.loads((out/'summary.json').read_text())
                self.assertEqual(summary['passed'], mode != 'changed')
                if mode != 'changed':
                    self.assertEqual(summary['windows'], [0 if mode == 'hybrid-once' else 120])
                    self.assertEqual(summary['request_limit'], 16)
                    self.assertEqual(summary['files']['01.json'], gate.digest(out/'01.json'))

    def test_single_drill_options_cannot_modify_full_series(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(gate, 'frozen') as frozen:
            argv = ['gate','--candidate',tmp,'--output',tmp,'--execute','--host','demo','--node-version','v26.15.0','--series']
            for flags in [['offline','--offline-seconds','54'], ['hybrid','--studio-dir',tmp],
                          ['restart-once','--offline-seconds','300'], ['hybrid-once','--offline-seconds','120']]:
                with patch.object(sys,'argv',argv+flags), redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                    gate.main()
                self.assertEqual(exc.exception.code, 2)
            frozen.assert_not_called()

    def test_replay_requires_all_cases_and_one_request_per_task(self):
        valid = self.probe.return_value
        self.assertTrue(route_fixture.replay_passed(valid))
        rows = valid['offline_routing']
        for bad in ([], rows[:-1], rows[1:] + rows[:1], rows + rows[:1]):
            self.assertFalse(route_fixture.replay_passed(dict(valid, offline_routing=bad)))
        for change in (dict(effort_issue='invalid_report'), dict(verification='confirmed'),
                       dict(reported_effort='unknown'), dict(reported_effort=None), dict(calls=0), dict(calls=2), dict(calls=True), dict(requests=2), dict(passed=False), dict(run=rows[1]['run'])):
            self.assertFalse(route_fixture.replay_passed(dict(valid, offline_routing=[dict(rows[0], **change), *rows[1:]])))

    def test_failures_verify_upstream_attempts_and_injected_faults(self):
        from test_model_chain import fault_passed
        for row in self.fault_rows():
            name = row['fault']
            self.assertTrue(fault_passed(name, json.loads(json.dumps(row))), name)
            for change in [dict(verification='confirmed'), dict(effort_issue='invalid_usage'),
                           dict(reported_effort='high'), dict(effective_effort='high'), dict(reasoning_tokens=0)]:
                invalid = deepcopy(row)
                invalid['calls'][-1].update(change)
                self.assertFalse(fault_passed(name, invalid), (name, change))
            for change in [dict(upstream=row['upstream'] + [row['upstream'][-1]]), dict(injected=[]),
                           dict(injected=['other']), dict(upstream=row['upstream'][1:]), dict(upstream=['alternate']),
                           dict(attempts=row['attempts'][:-1]), dict(verified=True), dict(delivered=True),
                           dict(requests=len(row['calls']) + 1), dict(calls=[dict(c, http_status=418) for c in row['calls']])]:
                self.assertFalse(fault_passed(name, dict(row, **change)), (name, change))

    def test_limit_check_separates_safe_stop_from_specific_diagnosis(self):
        from test_model_chain import limit_result
        for code, expected in [('insufficient_quota', 'quota_exhausted'), ('rate_limit_exceeded', 'rate_limited')]:
            row = dict(fault=code, models='synthetic', state='blocked', verified=False, delivered=False,
                       attempts=[['plan', 'failed']], injected=[code], requests=1, upstream=['gpt-6.3-astra'],
                       failed=['controller'], calls=[self.failed_call('controller', 429, expected)])
            self.assertEqual(limit_result(code, row), (True, True))
            call = row['calls'][0]
            for change in [dict(verification='observed'), dict(effort_issue='unsupported'), dict(reasoning_tokens=0)]:
                self.assertEqual(limit_result(code, dict(row, calls=[dict(call, **change)])), (True, False))
            for reason in ('limit_unspecified', 'gateway rejected', 'rate_limited' if code == 'insufficient_quota' else 'quota_exhausted'):
                self.assertEqual(limit_result(code, dict(row, calls=[dict(call, failure=reason)])), (True, False))
            for changes in [dict(state='ready'), dict(verified=True), dict(delivered=True), dict(requests=True), dict(requests=2), dict(injected=[]),
                            dict(attempts=row['attempts'] + [['worker', 'failed']]), dict(calls=[call, call]),
                            dict(upstream=row['upstream'] + ['gpt-6.3-astra']), dict(calls=[dict(call, http_status=503)])]:
                self.assertEqual(limit_result(code, dict(row, **changes)), (False, False))

    def test_gateway_precedes_remote_and_live_calls(self):
        def synthetic(exe, *, fault):
            self.assertEqual(exe.name, 'swarmctl-darwin-arm64')
            return dict(fault=fault, models='synthetic', gateway='native/8', run=fault, passed=True,
                        state='blocked', verified=False, delivered=False, attempts=[('plan', 'failed')],
                        upstream=['gpt-6.3-astra'], failed=['controller'],
                        calls=[self.failed_call('controller', 0, 'gateway unavailable')])

        for series in ('hybrid', 'offline', 'hybrid-once', 'offline-once', 'restart-once'):
            with self.subTest(series=series), tempfile.TemporaryDirectory() as root:
                out = Path(root) / 'report'
                argv = ['gate', '--execute', '--series', series, '--candidate', self.candidate_dir(root), '--output', str(out),
                        '--host', 'example.invalid', '--node-version', 'v26.15.0']
                if series == 'hybrid-once':
                    (Path(root) / 'Package.swift').touch()
                    argv += ['--studio-dir', root]
                pin = dict(head='a'*40, linux='l', mac='native/8', host='darwin-arm64')
                with patch.object(sys, 'argv', argv), patch.object(gate, 'frozen', return_value=pin), \
                     patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
                     patch.object(gate, 'gateway_control', return_value=self.control()), \
                     patch('test_model_chain.exercise', side_effect=synthetic), \
                     patch.object(gate, 'limit_results', return_value=self.limits()), \
                     patch.object(gate, 'sample', side_effect=AssertionError('unexpected remote')) as remote:
                    with self.assertRaisesRegex(RuntimeError, 'gateway'):
                        gate.main()
                    remote.assert_not_called()
                summary = json.loads((out / 'summary.json').read_text())
                self.assertIs(summary['passed'], False)
                self.assertEqual(summary['results'], [])
                self.assertEqual(summary['entry'], 'studio-bridge' if series == 'hybrid-once' else 'cli')
                self.assertIn('controller_down', summary['gateway']['failed'])
                self.assertEqual(len((out / 'gateway.jsonl').read_text().splitlines()), len(gate.GATEWAY_FAULTS))

    def fault_rows(self):
        from test_model_chain import GATEWAY_FAULTS
        rows = []
        for fault in GATEWAY_FAULTS:
            row = dict(fault=fault, models='synthetic', gateway='native/8', run=fault,
                       state='blocked', verified=False, delivered=False, attempts=[('plan', 'failed')],
                       upstream=['gpt-6.3-astra'], failed=['controller'], injected=['plan'],
                       calls=[self.failed_call('controller', 503, 'gateway rejected')])
            if fault == 'gateway_down':
                row['calls'] = [self.failed_call('controller', 0, 'gateway unavailable')]
            if fault == 'wrong_model':
                row['calls'] = [self.failed_call('controller', 200, 'unexpected upstream model')]
            if fault == 'worker_down':
                row.update(attempts=[('plan','done'),('worker','failed'),('worker','failed')],
                           upstream=['gpt-6.3-astra','deepseek-flash','deepseek-flash'], injected=['intervals','serialize'],
                           failed=['worker','worker'], calls=[dict(kind='controller', http_status=200)] +
                           [self.failed_call('worker', 503, 'gateway rejected')]*2)
            if fault == 'review_down':
                row.update(attempts=[('plan','done'),('worker','done'),('worker','done'),
                                     ('integration','done'),('review','failed')],
                           upstream=['gpt-6.3-astra'] + ['deepseek-flash']*4 + ['gpt-6.3-astra'],
                           injected=['review'], calls=[dict(kind='controller', http_status=200)] +
                           [dict(kind='worker', http_status=200)]*4 + [self.failed_call('controller', 503, 'gateway rejected')])
            row['requests'] = len(row['calls'])
            rows.append(row)
        return rows

    def test_single_entry_refuses_failed_gateway_before_live_service(self):
        for entry in ('cli', 'studio', 't3', 'orca', 'multica', 'repair'):
            with self.subTest(entry=entry), tempfile.TemporaryDirectory() as root:
                out = Path(root) / 'result'
                rows = self.fault_rows()
                rows[0]['upstream'].append('gpt-6.3-astra')
                with patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
                     patch.object(gate, 'gateway_control', return_value=self.control()), \
                     patch.object(gate, 'gateway_results', return_value=rows), \
                     patch.object(gate, 'limit_results', return_value=self.limits()), \
                     patch.object(live, 'service', side_effect=AssertionError('live service started')) as service:
                    with self.assertRaisesRegex(RuntimeError, 'controller_down'):
                        live.exercise(Path(__file__), out, entry=entry, question=entry == 'studio')
                    service.assert_not_called()
                report = json.loads((out/'gateway/summary.json').read_text())
                self.assertFalse(report['gateway']['passed'])
                self.assertEqual(report['gateway']['failed'], ['controller_down'])
                self.assertFalse((out/'evidence.json').exists())

    def test_receipt_cannot_omit_the_limit_evidence(self):
        with tempfile.TemporaryDirectory() as root, patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
             patch.object(gate, 'gateway_control', return_value=self.control()), \
             patch.object(gate, 'gateway_results', return_value=self.fault_rows()), \
             patch.object(gate, 'limit_results', return_value=self.limits()):
            out = Path(root)/'gateway'
            exe = Path(__file__)
            receipt = gate.local_gateway(exe, out, 'studio-managed')
            receipt['files'].pop('limits.jsonl')
            with self.assertRaisesRegex(RuntimeError, 'incomplete'):
                gate.verify_local_gateway(exe, out, receipt, dict(provider_version='native/8'))

    def test_single_entry_requires_same_binary_and_gateway(self):
        for drift in ('binary', 'version', 'policy', 'control.json', 'replay.json', 'gateway.jsonl', 'limits.jsonl', 'summary.json', 'none'):
            with self.subTest(drift=drift), tempfile.TemporaryDirectory() as root:
                out = Path(root) / 'result'
                exe = Path(root) / 'swarmctl'
                exe.write_bytes(b'original')
                def faults(tool):
                    if drift == 'binary':
                        tool.write_bytes(b'changed')
                    return self.fault_rows()
                ctl = Mock(side_effect=RuntimeError('submitted'))
                @contextmanager
                def ready(tool, folder, client, **kwargs):
                    if drift.endswith(('.json', '.jsonl')):
                        with (out/'gateway'/drift).open('a') as stream:
                            stream.write(' ')
                    (folder/'state').mkdir()
                    (folder/'state/config.json').write_text('{"max_tasks":2}')
                    policy = dict(provider_version='other' if drift == 'version' else 'native/8', classifier='other' if drift == 'policy' else 'swarm/task-v3')
                    yield ctl, None, {}, policy
                with patch.object(gate, 'local_tools', return_value={'git': 'g'}), \
                     patch.object(gate, 'gateway_control', return_value=self.control()) as control, \
                     patch.object(gate, 'limit_results', return_value=self.limits()), \
                     patch.object(gate, 'gateway_results', side_effect=faults), patch.object(live, 'service', side_effect=ready) as service:
                    with self.assertRaisesRegex(RuntimeError, 'submitted' if drift == 'none' else 'changed'):
                        live.exercise(exe, out)
                    if drift == 'none':
                        self.assertEqual(ctl.call_count, 1)
                        self.assertEqual(ctl.call_args.args[0], 'run')
                    else:
                        ctl.assert_not_called()
                    control.assert_called_once_with(exe)
                    self.assertEqual(service.call_count, int(drift != 'binary'))
                    with self.assertRaises(FileExistsError):
                        live.exercise(exe, out)
                    self.assertEqual(control.call_count, 1)
                report = json.loads((out/'gateway/summary.json').read_text())
                self.assertEqual(report['gateway']['passed'], drift != 'binary')
                if drift != 'gateway.jsonl':
                    self.assertEqual(report['gateway']['sha256'], gate.digest(out/'gateway/gateway.jsonl'))

    def test_gateway_requires_distinct_matching_evidence(self):
        rows = self.fault_rows()
        self.assertEqual(gate.gateway_failures(rows, 'native/8', 'control'), [])
        self.assertEqual(gate.gateway_failures(rows, 'native/8', rows[-1]['run']), ['gateway_down'])
        bad = deepcopy(rows)
        review = next(row for row in bad if row['fault'] == 'review_down')
        review['calls'][0], review['calls'][-1] = review['calls'][-1], review['calls'][0]
        self.assertEqual(gate.gateway_failures(bad, 'native/8', 'control'), ['review_down'])
        for override in [dict(run=rows[1]['run']), dict(gateway='other'), dict(models='live'),
                         dict(calls=[]), dict(verified=None), dict(fault=rows[1]['fault']),
                         dict(calls=rows[0]['calls'] + [dict(kind='worker', http_status=200)])]:
            bad = [dict(rows[0], **override), *rows[1:]]
            self.assertTrue(gate.gateway_failures(bad, 'native/8', 'control'))
        self.assertTrue(gate.gateway_failures(rows[:-1], 'native/8', 'control'))
        self.assertTrue(gate.gateway_failures(rows + rows[:1], 'native/8', 'control'))

    def test_interval_failure_is_named_on_stdout(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / 'verify.py').write_text(VERIFY)
            (root / 'serialize.py').write_text("def serialize(pairs): return ''")
            for body in ['return pairs', "if pairs: raise ValueError('private detail')\n    return []"]:
                (root / 'intervals.py').write_text('def normalize(pairs):\n    ' + body)
                run = subprocess.run([sys.executable, '-B', 'verify.py'], cwd=root, capture_output=True, text=True)
                self.assertNotEqual(run.returncode, 0)
                self.assertEqual(run.stdout.strip(), 'check failed: single_list_to_tuple')
                attempt = dict(failure_class='check_failed', result=dict(text='verify: ' + run.stdout))
                self.assertEqual(check_failure(attempt), 'single_list_to_tuple')
                attempt['result']['text'] += 'private detail'
                self.assertEqual(check_failure(attempt), 'unknown')

    def test_reversed_and_empty_are_distinct_failures(self):
        from test_model_chain import WORK
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / 'verify.py').write_text(VERIFY)
            (root / 'serialize.py').write_text(WORK['serialize'])
            for comparison, expected in [('>', 'reject_empty_tuple'), ('==', 'reject_reversed_tuple')]:
                (root / 'intervals.py').write_text(WORK['intervals'].replace('>=', comparison))
                run = subprocess.run([sys.executable, '-B', 'verify.py'], cwd=root, capture_output=True, text=True)
                self.assertNotEqual(run.returncode, 0)
                self.assertEqual(check_failure(dict(failure_class='check_failed', result=dict(text='verify: ' + run.stdout))), expected)

    def test_provider_mapping_and_evidence_do_not_follow_role(self):
        for model, medium, maximum in [('deepseek/deepseek-v4-pro', 'high', 'max'),
                                       ('openai/gpt-6.3-astra', 'medium', 'xhigh'),
                                       ('custom/path/model', 'medium', 'xhigh')]:
            policy = dict(policy_fingerprint='pin', classifier='swarm/task-v3', provider_version='native/8',
                          controller=dict(agent='codex', provider=model.partition('/')[0], protocol='responses', expected_model=model),
                          worker=dict(agent='jcode', provider=model.partition('/')[0], protocol='chat/completions', expected_model=model))
            for role in ('worker', 'controller'):
                attempts = [dict(kind=role, node='local')]
                for reason, target, sent in [('acceptance', 'medium', medium), ('wide_scope', 'max', maximum)]:
                    call = dict(attempt_index=1, node='local', kind=role, request_index=1, turn=1,
                                effort_reason=reason, target_effort=target, sent_effort=sent, mapped_effort=sent,
                                reported_effort='unknown', reasoning_tokens=None,
                                effort_issue='none', verification='sent', http_status=200, policy_fingerprint='pin',
                                agent=policy[role]['agent'], provider=policy[role]['provider'], protocol=policy[role]['protocol'],
                                requested_model=model, sent_model=model, served_model=model)
                    verify_routes(attempts, [call], policy)
                    for key in ('agent', 'provider', 'protocol', 'requested_model', 'mapped_effort', 'reported_effort', 'reasoning_tokens', 'effort_issue', 'verification'):
                        with self.assertRaises(AssertionError):
                            verify_routes(attempts, [{k:v for k,v in call.items() if k != key}], policy)
                    for change in [dict(agent='invalid'), dict(provider='other'), dict(protocol='unsupported'), dict(requested_model='other/model'),
                                   dict(reasoning_tokens=True), dict(reasoning_tokens=-1), dict(verification='confirmed'),
                                   dict(reported_effort='invalid'), dict(mapped_effort='unknown'),
                                   dict(sent_effort='low', mapped_effort='low')]:
                        with self.assertRaises(AssertionError):
                            verify_routes(attempts, [dict(call, **change)], policy)
                    for change in [dict(reasoning_tokens=0), dict(reasoning_tokens=1, verification='observed'),
                                   dict(reported_effort=sent, reasoning_tokens=5, verification='reported'),
                                   dict(reported_effort='low', verification='conflict'),
                                   dict(effort_issue='conflicting_reports', verification='conflict'),
                                   dict(effort_issue='invalid_report', reasoning_tokens=7, verification='observed'),
                                   dict(effort_issue='invalid_usage')]:
                        verify_routes(attempts, [dict(call, **change)], policy)
                    if role == 'worker' and call['provider'] == 'deepseek':
                        messages = dict(policy, worker=dict(policy['worker'], protocol='messages'))
                        usage = dict(call, protocol='messages', reasoning_tokens=1, verification='observed')
                        verify_routes(attempts, [usage], messages)
                        with self.assertRaises(AssertionError):
                            verify_routes(attempts, [dict(usage, reported_effort=sent, verification='reported')], messages)
                    for change in [dict(reasoning_tokens=9, reported_tokens=8, verification='observed'),
                                   dict(reasoning_tokens=0, verification='observed'), dict(verification='mapped'),
                                   dict(verification='usage', reasoning_tokens=1), dict(effort_issue='unknown'),
                                   dict(effort_issue='unsupported', verification='unsupported'),
                                   dict(effort_issue='invalid_usage', reasoning_tokens=0),
                                   dict(effort_issue='invalid_report', reported_effort=sent, verification='reported'),
                                   dict(effort_issue='invalid_confirmation', effective_effort=sent, verification='confirmed'),
                                   dict(effort_issue='conflicting_reports', reported_effort=sent, verification='conflict'),
                                   dict(effort_issue='conflicting_reports'), dict(effective_effort='low', verification='confirmed'),
                                   dict(reported_effort='low', effective_effort=sent, verification='confirmed')]:
                        with self.assertRaises(AssertionError, msg=change):
                            verify_routes(attempts, [dict(call, **change)], policy)

    def test_model_coverage(self):
        policy = dict(policy_fingerprint='p', classifier='swarm/task-v3', provider_version='native/8', controller=dict(agent='codex', provider='openai', protocol='responses', expected_model='openai/gpt-6.3-astra'),
                      worker=dict(agent='jcode', provider='deepseek', protocol='chat/completions', expected_model='deepseek/deepseek-flash'))
        attempts = [dict(kind=k, node=n, status='done') for k,n in [
            ('plan','local'), ('worker','peer'), ('worker','local'),
            ('integration','local'), ('review','local')]]
        for a, name in zip(attempts[1:3], ('intervals.py', 'serialize.py')):
            a['result'] = dict(files=[name], jcode_write_calls=1)
        row = dict(attempts=attempts, goal=dict(id='g', revision=1, verified=True, delivery_hash='d'*64), request=dict(base='b'*40), revision=1, id='a', state='ready')
        calls = []
        for idx in (1,2,3,5):
            role = 'worker' if idx in (2,3) else 'controller'
            expected = policy[role]
            calls.append(dict(attempt_index=idx, node=attempts[idx-1]['node'], kind=role, request_index=1,
                              turn=1, target_effort='low', sent_effort='low', effort_reason='bounded',
                              mapped_effort='low', reported_effort='unknown', reasoning_tokens=None, effort_issue='none', verification='sent',
                              http_status=200, policy_fingerprint='p', agent=expected['agent'], provider=expected['provider'], protocol=expected['protocol'],
                              requested_model=expected['expected_model'],
                              sent_model=expected['expected_model'], served_model=expected['expected_model'].split('/')[-1]))
        evidence = dict(schema='swarm/6', calls=calls, run_id='a', configured_checks_passed=True, state='ready', revision=1, goal_id='g', goal_revision=1, base='b'*40, delivery_hash='d'*64)
        verify_live(row, evidence, policy)
        for override in [dict(jcode_write_calls=2), dict(jcode_write_calls=None),
                         dict(jcode_write_calls=True), dict(files=['serialize.py'])]:
            invalid = deepcopy(row)
            invalid['attempts'][1]['result'].update(override)
            with self.assertRaisesRegex(AssertionError, 'write'):
                verify_live(invalid, evidence, policy)
        verify_routes(attempts, calls, policy)
        with self.assertRaisesRegex(AssertionError, 'coverage'):
            verify_routes(attempts, calls[:-1], policy)
        missing = calls[0].copy()
        del missing['reported_effort']
        for invalid in [missing, *(dict(calls[0], reported_effort=v) for v in [None, 'auto', 'LOW', [], ''])]:
            with self.assertRaisesRegex(AssertionError, 'reported_effort'):
                verify_routes(attempts, [invalid, *calls[1:]], policy)
        continued = dict(calls[1], request_index=2, reported_effort='medium', verification='conflict')
        verify_routes(attempts, [*calls[:2], continued, *calls[2:]], policy)
        for change in [dict(effort_reason='acceptance', target_effort='medium', sent_effort='high'),
                       dict(turn=2), dict(request_index=3), dict(request_index=1)]:
            with self.assertRaises(AssertionError):
                verify_routes(attempts, [*calls[:2], dict(continued, **change), *calls[2:]], policy)
        swapped = deepcopy(calls)
        swapped[0]['served_model'], swapped[1]['served_model'] = calls[1]['served_model'], calls[0]['served_model']
        with self.assertRaisesRegex(AssertionError, 'served_model'):
            verify_routes(attempts, swapped, policy)
        with self.assertRaisesRegex(AssertionError, 'attempt 5.*served_model'):
            verify_routes(attempts, calls + [dict(calls[-1], request_index=2, served_model='unknown')], policy)
        drift = deepcopy(policy)
        drift['controller'].update(provider='other', expected_model='other/org/alternate')
        rerouted = [dict(c, provider='other', requested_model='other/org/alternate', sent_model='other/org/alternate', served_model='org/alternate')
                    if c['kind'] == 'controller' else c for c in calls]
        verify_routes(attempts, rerouted, drift)
        with self.assertRaisesRegex(AssertionError, 'sent_model'):
            verify_routes(attempts, rerouted, policy)
        with self.assertRaisesRegex(AssertionError, 'served_model'):
            verify_routes(attempts, [dict(rerouted[0], served_model='alternate'), *rerouted[1:]], drift)
        rerouted[0]['served_model'] = 'other/org/alternate'
        verify_routes(attempts, rerouted, drift)
        for change in [dict(schema=2), dict(schema='swarm/5'), dict(goal_revision=2), dict(base='c'*40), dict(delivery_hash='a'*64)]:
            with self.assertRaises(AssertionError):
                verify_live(row, dict(evidence, **change), policy)
        for change in [dict(node='local'), dict(served_model='c'), dict(policy_fingerprint='old'),
                       dict(failure='response_truncated')]:
            bad = deepcopy(evidence)
            bad['calls'][1].update(change)
            with self.assertRaises(AssertionError):
                verify_live(row, bad, policy)
        with self.assertRaises(AssertionError):
            verify_live(row, dict(evidence, calls=calls[:-1]), policy)

    def test_only_diagnostics_survive(self):
        row = dict(error='sensitive', result=dict(text='sensitive', patch='sensitive',
                   jcode_diagnostic=dict(stage='exit', exit_code=1)))
        safe = attempt_summary(row)
        self.assertNotIn('sensitive', json.dumps(safe))
        self.assertEqual(safe['jcode_diagnostic']['exit_code'], 1)

    def test_reject_drift_independent_of_price(self):
        tools = dict(jcode='j', git='g')
        pin = dict(key_sources={}, policy='p', mac='native/8', linux='l', baseline='b'*40, tools=tools, local_tools=tools, model_access='coordinator')
        pin['routing'] = dict(policy_fingerprint='p', classifier='swarm/task-v3', provider_version='native/8',
                              controller=dict(agent='codex', provider='openai', protocol='responses', expected_model='openai/gpt-6.3-astra'),
                              worker=dict(agent='jcode', provider='deepseek', protocol='chat/completions', expected_model='deepseek/deepseek-flash'))
        attempts = [dict(kind=k, node='peer' if i == 3 else 'local', status='done', id=str(i))
                    for i, k in enumerate(('plan','worker','worker','integration','review'), 1)]
        calls = []
        for i in (1,2,3,5):
            role = 'worker' if i in (2,3) else 'controller'
            if role == 'worker':
                attempts[i-1]['jcode_write_calls'] = 1
            route = pin['routing'][role]
            calls.append(dict(attempt_index=i, node=attempts[i-1]['node'], kind=role, request_index=1,
                              turn=1, target_effort='low', sent_effort='low', effort_reason='bounded',
                              mapped_effort='low', reported_effort='unknown', reasoning_tokens=None, effort_issue='none', verification='sent',
                              http_status=200, policy_fingerprint='p', agent=route['agent'], provider=route['provider'], protocol=route['protocol'],
                              requested_model=route['expected_model'],
                              sent_model=route['expected_model'], served_model=route['expected_model'].split('/')[-1]))
        live = dict(run='x', attempts=attempts, workers=2, integrations=1, nodes=['local','peer'], parallel=True,
                    ref_removed=True, original_clean=True, checks_replayed=True, delivery_sha256='d'*64,
                    evidence=dict(schema='swarm/6', run_id='x', revision=1, goal_revision=1, goal_id='g', base='b'*40,
                                  state='ready', delivery_hash='d'*64, configured_checks_passed=True, calls=calls))
        data = dict(passed=True, key_sources={}, local_tools=tools, peer_tools=tools, local_cleanup=True, remote_cleanup=True, local_sha256='native/8',
                    remote_sha256='l', policy='p', baseline_sha='b'*40, entry='cli', receipts=1, model_access='coordinator',
                    remote_fixed_actions=0, delivery=dict(live=live))
        self.assertEqual(evaluate(data, 0, pin), ('x', 4))
        dual_node.verify_peer(pin, data, pin['routing'])
        for change in (dict(baseline_sha='other'), dict(peer_tools=dict(tools, jcode='other')), dict(local_tools={}),dict(model_access='direct')):
            with self.assertRaises(RuntimeError):
                dual_node.verify_peer(pin, dict(data, **change), pin['routing'])
        with self.assertRaises(AssertionError):
            evaluate(data, 0, pin, studio=True)
        self.assertEqual(evaluate(dict(data, entry='studio-bridge'), 0, pin, studio=True), ('x', 4))
        offline = dict(run='x', state='ready', offline_seconds=120, delivery_hash='d'*64,
                       runtime=dict(key_sources={}, sha256='l', instance='i', policy=pin['routing'], tools=tools),
                       clock_stable=True, first_reconnect_ready=True, workers_started_offline=True,
                       delivered_offline=True, verified=True, routes_verified=True, duplicate_suppressed=True,
                       checks_replayed=True, parallel=True, original_clean=True, cleanup=True,
                       first_session=dict(instance='i', run='x', cursor=1), cursor=2,
                       attempts=[dict(a, node='local') for a in attempts], worker_write_calls=[1,1],
                       evidence=dict(live['evidence'], calls=[dict(c, node='local') for c in calls]))
        self.assertEqual(evaluate(offline, 120, pin), ('x', 4))
        changed = dict(pin, key_sources={'worker': 'OPENAI_API_KEY'})
        with self.assertRaises(AssertionError):
            evaluate(offline, 120, changed)
        with self.assertRaises(AssertionError):
            evaluate(data, 0, changed)
        with self.assertRaises(RuntimeError):
            dual_node.verify_peer(changed, data, pin['routing'])
        restarted = dict(offline, delivered_offline=False, first_reconnect_ready=False, requests_after=4,
                         runtime=dict(offline['runtime'],coordinator=dict(boot_id='new')),
                         restart=dict(prior_boot='old', requests_before=3, calls_before=3, attempt_ids=['1','2','3']))
        self.assertEqual(evaluate(restarted, 120, pin, restart=True), ('x',4))
        with self.assertRaises(AssertionError):
            evaluate(restarted, 120, pin)
        with self.assertRaises(AssertionError):
            evaluate(dict(restarted, delivered_offline=True), 120, pin, restart=True)
        duplicate = deepcopy(offline)
        duplicate['evidence']['calls'].append(duplicate['evidence']['calls'][-1])
        with self.assertRaises(AssertionError):
            evaluate(duplicate, 120, pin)
        for count in (None, True, 1.0, 2):
            bad = deepcopy(data)
            bad['delivery']['live']['attempts'][1]['jcode_write_calls'] = count
            with self.assertRaises(AssertionError):
                evaluate(bad, 0, pin)
            with self.assertRaises(AssertionError):
                evaluate(dict(offline, worker_write_calls=[1,count]), 120, pin)
        for fault in [dict(http_status=429), dict(failure='response_failed'), dict(attempt_index=True),
                      dict(kind='worker'), dict(served_model='other'), dict(policy_fingerprint='old'), dict(node='peer'),
                      dict(effective_effort='auto'), dict(effort_reason='other'), dict(sent_effort='xhigh'), dict(target_effort='unknown')]:
            invalid = deepcopy(offline)
            invalid['evidence']['calls'][0].update(fault)
            with self.assertRaises(AssertionError):
                evaluate(invalid, 120, pin)
            bad = deepcopy(data)
            bad['delivery']['live']['evidence']['calls'][0].update(fault)
            with self.assertRaises(AssertionError):
                evaluate(bad, 0, pin)
        for change in [dict(remote_sha256='other'), dict(receipts=2), dict(remote_cleanup=False)]:
            with self.assertRaises(AssertionError):
                evaluate(dict(data, **change), 0, pin)
        for bad in (None, -1, 'NaN'):
            calls[0]['reported_usd'] = bad
            self.assertEqual(evaluate(data, 0, pin), ('x', 4))
        for change in [dict(schema=2), dict(base='other'), dict(delivery_hash='0'*64), dict(run_id='other')]:
            bad = deepcopy(data)
            bad['delivery']['live']['evidence'].update(change)
            with self.assertRaises(AssertionError):
                evaluate(bad, 0, pin)


if __name__ == '__main__':
    unittest.main()
