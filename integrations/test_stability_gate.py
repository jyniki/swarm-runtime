"""Exercise negative evidence paths without network or model calls."""
from copy import deepcopy
import json
import unittest

from dual_node import attempt_summary, verify_live
from live import verify_routes
from stability_gate import evaluate


class GateTests(unittest.TestCase):
    def test_model_coverage(self):
        policy = dict(policy_fingerprint='p', controller=dict(group='group/swarm-controller', expected_model='openai/gpt-6.3-astra'),
                      worker=dict(group='group/swarm-worker', expected_model='deepseek/deepseek-flash'))
        attempts = [dict(kind=k, node=n, status='done') for k,n in [
            ('plan','local'), ('worker','peer'), ('worker','local'),
            ('integration','local'), ('review','local')]]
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
        calls = [dict(attempt_index=i, reported_usd=.01, http_status=200) for i in (1,2,3,5)]
        live = dict(run='x', workers=2, integrations=1, nodes=['local','peer'], parallel=True,
                    ref_removed=True, original_clean=True, checks_replayed=True, delivery_sha256='d'*64,
                    evidence=dict(schema='swarm/4', run_id='x', revision=1, goal_revision=1, goal_id='g', base='b'*40,
                                  state='ready', delivery_hash='d'*64, configured_checks_passed=True, calls=calls))
        data = dict(passed=True, local_tools=tools, peer_tools=tools, local_cleanup=True, remote_cleanup=True, local_sha256='m',
                    remote_sha256='l', policy='p', baseline_sha='b'*40, entry='cli', receipts=1,
                    remote_fixed_actions=0, delivery=dict(live=live))
        self.assertEqual(evaluate(data, 0, pin), ('x', 4))
        for fault in [dict(http_status=429), dict(failure='response_failed')]:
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
