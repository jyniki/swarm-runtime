"""Exercise negative evidence paths without network or model calls."""
from copy import deepcopy
import json
import unittest

from dual_node import attempt_summary, verify_live
from stability_gate import evaluate


class GateTests(unittest.TestCase):
    def test_model_coverage(self):
        policy = dict(policy_fingerprint='p', controller=dict(group='gc', expected_model='o/c'),
                      worker=dict(group='gw', expected_model='d/w'))
        attempts = [dict(kind=k, node=n, status='done') for k,n in [
            ('plan','local'), ('worker','peer'), ('worker','local'),
            ('integration','local'), ('review','local')]]
        row = dict(attempts=attempts, goal=dict(verified=True), revision=1, id='a')
        calls = []
        for idx in (1,2,3,5):
            role = 'worker' if idx in (2,3) else 'controller'
            expected = policy[role]
            calls.append(dict(attempt_index=idx, node=attempts[idx-1]['node'], kind=role,
                              http_status=200, policy_fingerprint='p', requested_model=expected['group'],
                              sent_model=expected['expected_model'], served_model=expected['expected_model'][-1]))
        evidence = dict(calls=calls, run_id='a', configured_checks_passed=True)
        verify_live(row, evidence, policy)
        for change in [dict(node='local'), dict(served_model='c'), dict(policy_fingerprint='old')]:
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

    def test_reject_drifts_and_unpriced(self):
        tools = dict(jcode='j', magpie='m', git='g')
        pin = dict(policy='p', mac='m', linux='l', baseline='b', tools=tools, local_tools=tools)
        calls = [dict(attempt_index=i, reported_usd=.01) for i in (1,2,3,5)]
        live = dict(run='x', workers=2, integrations=1, nodes=['local','peer'], parallel=True,
                    ref_removed=True, original_clean=True, checks_replayed=True, calls=calls)
        data = dict(passed=True, local_tools=tools, peer_tools=tools, local_cleanup=True, remote_cleanup=True, local_sha256='m',
                    remote_sha256='l', policy='p', baseline_sha='b', entry='cli', receipts=1,
                    remote_fixed_actions=0, delivery=dict(live=live))
        self.assertEqual(evaluate(data, 0, pin)[:2], ('x', 4))
        for change in [dict(remote_sha256='other'), dict(receipts=2), dict(remote_cleanup=False)]:
            with self.assertRaises(AssertionError):
                evaluate(dict(data, **change), 0, pin)
        for bad in (None, -1, 'NaN'):
            calls[0]['reported_usd'] = bad
            with self.assertRaises(ValueError):
                evaluate(data, 0, pin)


if __name__ == '__main__':
    unittest.main()
