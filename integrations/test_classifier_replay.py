import contextlib
import io
import json
import sys
import unittest
from unittest.mock import patch

import benchmark
from route_fixture import MODELS


class ReplayTests(unittest.TestCase):
    def test_missing_or_conflicting_receipt_rejects_a_successful_generation(self):
        for group, model in MODELS.items():
            calls = [('jev-latest', None), (model.split('/')[1], 'low')]
            for headers in [[], [''], ['timeout'], ['success', 'ok'], ['PRIVATE']]:
                with self.subTest(group=group, headers=headers):
                    result = benchmark.assess_replay(group, 1, calls, 200, headers)
                    self.assertFalse(result['passed'])
                    self.assertNotIn('PRIVATE', json.dumps(result))
            ok = benchmark.assess_replay(group, 1, calls, 200, [' OK '])
            self.assertTrue(ok['passed'])
            self.assertEqual((ok['requested'], ok['target'], ok['sent']), ('high', 'low', 'low'))
            for invalid in [calls[::-1], calls[1:], calls * 2, [calls[0], ('other', 'low')],
                            [calls[0], (calls[1][0], 'PRIVATE')]]:
                bad = benchmark.assess_replay(group, 1, invalid, 200, ['ok'])
                self.assertFalse(bad['passed'])
                self.assertNotIn('PRIVATE', json.dumps(bad))

    def test_classifier_failure_requires_observed_rejection_without_generation(self):
        for group, model in MODELS.items():
            attempts = [('jev-latest', None)] * 3
            blocked = benchmark.assess_replay(group, None, attempts, 503, [])
            self.assertTrue(blocked['passed'])
            self.assertEqual(blocked['classifier_calls'], 3)
            for calls, status, headers in [([], 503, []), (attempts, 200, []), (attempts, 503, ['ok']),
                                           (attempts + [(model.split('/')[1], 'high')], 503, [])]:
                self.assertFalse(benchmark.assess_replay(group, None, calls, status, headers)['passed'])

    def test_invalid_answers_must_be_rejected_even_if_client_discards_generation(self):
        for group, model in MODELS.items():
            for value in ('', 'not-a-level', '99'):
                for stream in (False, True):
                    calls = [('jev-latest', None)]
                    with self.subTest(group=group, value=value, stream=stream):
                        row = benchmark.assess_replay(group, value, calls, 502, [], stream)
                        self.assertTrue(row['passed'])
                        self.assertIsNone(row['target'])
                        for seen, status, headers in [([], 502, []), (calls, 200, []), (calls, 0, []),
                                (calls, 502, ['failed', 'succeeded']), (calls, 502, ['ok, failed']),
                                (calls + [(model.split('/')[1], 'high')], 502, [])]:
                            self.assertFalse(benchmark.assess_replay(group, value, seen, status, headers, stream)['passed'])

    def test_only_the_classifier_changes_between_levels(self):
        for variant in ('supported', 'fixed', 'inverted', 'version_change'):
            def probe(group, level, stream):
                calls = [('jev-latest', None)]
                if isinstance(level, int):
                    efforts = ('low', 'high', 'high', 'max') if group.endswith('worker') else benchmark.TARGETS
                    if variant == 'fixed' and group.endswith('worker'):
                        efforts = ('high',) * 4
                    elif variant == 'inverted':
                        efforts = tuple(reversed(efforts))
                    calls.append((MODELS[group].split('/')[1], efforts[level-1]))
                row = benchmark.assess_replay(group, level, calls, 200 if len(calls) == 2 else 503, ['ok'] if len(calls) == 2 else [], stream)
                row['gateway'] = 'magpie 0.1.2' if variant == 'version_change' and not level else 'magpie 0.1.1'
                return row
            with self.subTest(variant=variant), patch.object(benchmark, 'probe_replay', side_effect=probe):
                result = benchmark.replay()
                self.assertEqual({row['requested'] for row in result['offline_routing']}, {'high'})
                self.assertEqual(result['passed'], variant == 'supported')
                if not result['passed']:
                    self.assertTrue(result['failures'])

    def test_unavailable_gateway_does_not_expose_command_output(self):
        with patch.object(benchmark, 'probe_replay', side_effect=RuntimeError('PRIVATE')):
            report = benchmark.replay()
        self.assertFalse(report['passed'])
        self.assertNotIn('PRIVATE', json.dumps(report))

    def test_incompatible_gateway_keeps_both_group_reports_and_stops_before_load(self):
        def probe(group, level, stream):
            calls = [('jev-latest', None), (MODELS[group].split('/')[1], 'high')]
            return dict(benchmark.assess_replay(group, level, calls, 200, [], stream), gateway='magpie 0.1.1')
        output = io.StringIO()
        with patch.object(sys, 'argv', ['benchmark']), patch.object(benchmark, 'probe_replay', side_effect=probe), \
                patch.object(benchmark, 'sweep', side_effect=AssertionError('load started')), \
                contextlib.redirect_stdout(output), self.assertRaises(SystemExit) as exc:
            benchmark.main()
        self.assertEqual(exc.exception.code, 1)
        report = json.loads(output.getvalue())
        self.assertFalse(report['passed'])
        self.assertEqual(len(report['offline_routing']), 24)
        for group in MODELS:
            rows = [row for row in report['offline_routing'] if row['group'] == group]
            self.assertEqual([row['failure'] for row in rows], ['classification_unverified'] * 4 + ['generation_after_classifier_failure'] * 8)
            self.assertEqual([(r['scenario'], r['stream']) for r in rows[4:]],
                             [(name, stream) for stream in (False, True) for name in (
                                 'classifier_503', 'classifier_empty', 'classifier_invalid', 'classifier_out_of_range')])

    def test_replay_cannot_be_silently_skipped(self):
        with patch.object(sys, 'argv', ['benchmark', '--skip-replay', '--replay-only']), \
                contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
            benchmark.main()
        self.assertEqual(exc.exception.code, 2)


if __name__ == '__main__':
    unittest.main()
