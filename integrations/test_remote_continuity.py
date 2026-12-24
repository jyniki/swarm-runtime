from copy import deepcopy
import unittest

from remote_continuity import confirm_delivery, verify_window


class DeliveryTests(unittest.TestCase):
    def setUp(self):
        self.current = dict(snapshot=dict(id='run', state='awaiting_review', event_cursor=8,
                            attempts=[dict(id=n, status='done', kind=k) for n, k in
                                      [('a', 'worker'), ('b', 'worker'), ('c', 'integration')]]),
                            events=[dict(seq=8)], evidence=dict(configured_checks_passed=True, calls=[]),
                            patch='a'*64)
        self.timeline = dict(ready=10, verified=14, reconnected=25)
        self.before = dict(deepcopy(self.current), at=16)

    def test_marker_alone_or_changed_delivery_is_not_proof(self):
        receipt = confirm_delivery(self.before, self.current, self.timeline)
        self.assertEqual(receipt['attempts'], ['a', 'b', 'c'])
        self.assertEqual(receipt['cursor'], 8)
        for change in [dict(at=14), dict(at=25), dict(patch='b'*64), dict(events=[dict(seq=9)]),
                       dict(evidence=dict(configured_checks_passed=False, calls=[])),
                       dict(snapshot=dict(self.current['snapshot'], state='running'))]:
            with self.subTest(change=change), self.assertRaises(AssertionError):
                confirm_delivery(dict(self.before, **change), self.current, self.timeline)

    def test_window_is_bounded_by_client_absence(self):
        receipt = confirm_delivery(self.before, self.current, self.timeline)
        report = dict(timeline_ns=self.timeline, offline_receipt=receipt, run_id='run',
                      attempts=['a','b','c'], delivery_sha256='a'*64)
        verify_window(report, 7)
        for change in [dict(offline_receipt=None), dict(attempts=['a','c','b']),
                       dict(run_id='other'), dict(delivery_sha256='b'*64)]:
            with self.assertRaises(AssertionError):
                verify_window(dict(report, **change), 7)
        with self.assertRaises(AssertionError):
            verify_window(report, 6)


if __name__ == '__main__':
    unittest.main()
