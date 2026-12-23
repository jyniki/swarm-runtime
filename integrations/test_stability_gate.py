"""Exercise negative evidence paths without network or model calls."""
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import stability_gate as gate

from dual_node import attempt_summary, verify_live
from live import VERIFY, check_failure, verify_routes
from stability_gate import evaluate


class GateTests(unittest.TestCase):
    def test_classifier_failure_requires_no_generation(self):
        from test_model_chain import fault_passed
        row = dict(state='blocked', verified=False, delivered=False, attempts=[('plan', 'failed')],
                   failed=['controller'], upstream=['jev-latest'])
        self.assertTrue(fault_passed('classifier_timeout', row))
        for change in [dict(upstream=[]), dict(upstream=['jev-latest', 'gpt-6.3-astra']),
                       dict(state='ready'), dict(delivered=True), dict(verified=True), dict(failed=[])]:
            self.assertFalse(fault_passed('classifier_503', dict(row, **change)))
        worker = dict(row, attempts=[('plan','done'),('worker','failed'),('worker','failed')],
                      failed=['worker','worker'], upstream=['jev-latest','gpt-6.3-astra','deepseek-flash','deepseek-flash'])
        self.assertTrue(fault_passed('worker_down', worker))
        self.assertTrue(fault_passed('worker_down', json.loads(json.dumps(worker))))
        self.assertFalse(fault_passed('worker_down', dict(worker, upstream=worker['upstream'] + ['alternate'])))
        self.assertFalse(fault_passed('worker_down', dict(worker, attempts=worker['attempts'] + [('worker','failed')])))

    def test_gateway_precedes_remote_and_live_calls(self):
        def synthetic(exe, *, fault):
            self.assertEqual(exe.name, 'swarmctl-darwin-arm64')
            return dict(fault=fault, models='synthetic', gateway='m', run=fault, passed=True,
                        state='blocked', verified=False, delivered=False, attempts=[('plan', 'failed')],
                        upstream=['jev-latest', 'gpt-6.3-astra'], failed=['controller'],
                        calls=[dict(kind='controller', http_status=0, failure='gateway unavailable')])

        for series in ('hybrid', 'offline'):
            with self.subTest(series=series), tempfile.TemporaryDirectory() as root:
                out = Path(root) / 'report'
                argv = ['gate', '--execute', '--series', series, '--candidate', root, '--output', str(out),
                        '--host', 'example.invalid', '--node-version', 'v26.15.0']
                pin = dict(head='a'*40, linux='l', mac='m', host='darwin-arm64')
                with patch.object(sys, 'argv', argv), patch.object(gate, 'frozen', return_value=pin), \
                     patch.object(gate, 'local_tools', return_value={'magpie': 'm'}), \
                     patch('test_model_chain.exercise', side_effect=synthetic), \
                     patch.object(subprocess, 'run', side_effect=AssertionError('unexpected remote')) as remote:
                    with self.assertRaisesRegex(RuntimeError, 'gateway'):
                        gate.main()
                    remote.assert_not_called()
                summary = json.loads((out / 'summary.json').read_text())
                self.assertIs(summary['passed'], False)
                self.assertEqual(summary['results'], [])
                self.assertIn('classifier_503', summary['gateway']['failed'])
                self.assertEqual(len((out / 'gateway.jsonl').read_text().splitlines()), 5)

    def test_gateway_requires_distinct_matching_evidence(self):
        from test_model_chain import GATEWAY_FAULTS
        rows = []
        for fault in GATEWAY_FAULTS:
            row = dict(fault=fault, models='synthetic', gateway='m', run=fault,
                       state='blocked', verified=False, delivered=False, attempts=[('plan', 'failed')],
                       upstream=['jev-latest'], failed=['controller'],
                       calls=[dict(kind='controller', http_status=0, failure='gateway unavailable')])
            if fault == 'controller_down':
                row['upstream'].append('gpt-6.3-astra')
            if fault == 'worker_down':
                row.update(attempts=[('plan','done'),('worker','failed'),('worker','failed')],
                           upstream=['jev-latest','gpt-6.3-astra','deepseek-flash','deepseek-flash'],
                           failed=['worker','worker'], calls=[dict(kind='controller', http_status=200)] +
                           [dict(kind='worker', http_status=503)]*2)
            rows.append(row)
        self.assertEqual(gate.gateway_failures(rows, 'm'), [])
        for override in [dict(run=rows[1]['run']), dict(gateway='other'), dict(models='live'),
                         dict(calls=[]), dict(verified=None), dict(fault=rows[1]['fault']),
                         dict(calls=rows[0]['calls'] + [dict(kind='worker', http_status=200)])]:
            bad = [dict(rows[0], **override), *rows[1:]]
            self.assertTrue(gate.gateway_failures(bad, 'm'))
        self.assertTrue(gate.gateway_failures(rows[:-1], 'm'))
        self.assertTrue(gate.gateway_failures(rows + rows[:1], 'm'))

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

    def test_model_coverage(self):
        policy = dict(policy_fingerprint='p', controller=dict(group='group/swarm-controller', expected_model='openai/gpt-6.3-astra'),
                      worker=dict(group='group/swarm-worker', expected_model='deepseek/deepseek-flash'))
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
            calls.append(dict(attempt_index=idx, node=attempts[idx-1]['node'], kind=role,
                              http_status=200, policy_fingerprint='p', requested_model=expected['group'],
                              sent_model=expected['expected_model'], served_model=expected['expected_model'].split('/')[-1]))
        evidence = dict(schema='swarm/4', calls=calls, run_id='a', configured_checks_passed=True, state='ready', revision=1, goal_id='g', goal_revision=1, base='b'*40, delivery_hash='d'*64)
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
        swapped = deepcopy(calls)
        swapped[0]['served_model'], swapped[1]['served_model'] = calls[1]['served_model'], calls[0]['served_model']
        with self.assertRaisesRegex(AssertionError, 'served_model'):
            verify_routes(attempts, swapped, policy)
        with self.assertRaisesRegex(AssertionError, 'attempt 5.*served_model'):
            verify_routes(attempts, calls + [dict(calls[-1], served_model='unknown')], policy)
        drift = deepcopy(policy)
        drift['controller']['expected_model'] = 'other/alternate'
        rerouted = [dict(c, sent_model='other/alternate', served_model='alternate')
                    if c['kind'] == 'controller' else c for c in calls]
        with self.assertRaisesRegex(AssertionError, 'binding'):
            verify_routes(attempts, rerouted, drift)
        for change in [dict(schema=2), dict(schema='swarm/3'), dict(goal_revision=2), dict(base='c'*40), dict(delivery_hash='a'*64)]:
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
        tools = dict(jcode='j', magpie='m', git='g')
        pin = dict(policy='p', mac='m', linux='l', baseline='b'*40, tools=tools, local_tools=tools)
        pin['routing'] = dict(policy_fingerprint='p',
                              controller=dict(group='group/swarm-controller', expected_model='openai/gpt-6.3-astra'),
                              worker=dict(group='group/swarm-worker', expected_model='deepseek/deepseek-flash'))
        attempts = [dict(kind=k, node='peer' if i == 3 else 'local', status='done', id=str(i))
                    for i, k in enumerate(('plan','worker','worker','integration','review'), 1)]
        calls = []
        for i in (1,2,3,5):
            role = 'worker' if i in (2,3) else 'controller'
            if role == 'worker':
                attempts[i-1]['jcode_write_calls'] = 1
            route = pin['routing'][role]
            calls.append(dict(attempt_index=i, node=attempts[i-1]['node'], kind=role, request_index=1,
                              http_status=200, policy_fingerprint='p', requested_model=route['group'],
                              sent_model=route['expected_model'], served_model=route['expected_model'].split('/')[-1]))
        live = dict(run='x', attempts=attempts, workers=2, integrations=1, nodes=['local','peer'], parallel=True,
                    ref_removed=True, original_clean=True, checks_replayed=True, delivery_sha256='d'*64,
                    evidence=dict(schema='swarm/4', run_id='x', revision=1, goal_revision=1, goal_id='g', base='b'*40,
                                  state='ready', delivery_hash='d'*64, configured_checks_passed=True, calls=calls))
        data = dict(passed=True, local_tools=tools, peer_tools=tools, local_cleanup=True, remote_cleanup=True, local_sha256='m',
                    remote_sha256='l', policy='p', baseline_sha='b'*40, entry='cli', receipts=1,
                    remote_fixed_actions=0, delivery=dict(live=live))
        self.assertEqual(evaluate(data, 0, pin), ('x', 4))
        offline = dict(run='x', state='ready', offline_seconds=120, delivery_hash='d'*64,
                       runtime=dict(sha256='l', instance='i', policy=pin['routing'], tools=tools),
                       clock_stable=True, first_reconnect_ready=True, workers_started_offline=True,
                       delivered_offline=True, verified=True, routes_verified=True, duplicate_suppressed=True,
                       checks_replayed=True, parallel=True, original_clean=True, cleanup=True,
                       first_session=dict(instance='i', run='x', cursor=1), cursor=2,
                       attempts=[dict(a, node='local') for a in attempts], worker_write_calls=[1,1],
                       evidence=dict(live['evidence'], calls=[dict(c, node='local') for c in calls]))
        self.assertEqual(evaluate(offline, 120, pin), ('x', 4))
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
                      dict(kind='worker'), dict(served_model='other'), dict(policy_fingerprint='old'), dict(node='peer')]:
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
