"""Loopback-only receipt history probes. Run with python3 -B from this file."""

from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from threading import Thread
import unittest
from unittest.mock import patch

from profile import previous_receipt, blocked_event, configured_policy, scoped_goal


class LabModes(unittest.TestCase):
    def test_goal_requires_configured_models_and_current_policy(self):
        policy = dict(controller_group='group/swarm-controller', worker_group='group/swarm-worker',
                      controller_model='vendor/owner/controller', worker_model='cloud/worker:2', classifier='swarm/task-v1',
                      policy_version='native/3', stays='turn', effort='auto', routing='order')
        self.assertTrue(configured_policy(policy))
        for change in [dict(classifier='vendor/rank'), dict(policy_version='native/2'),
                       dict(classifier='unknown'), dict(controller_model='GROUP/controller'), dict(effort='low'),
                       dict(policy_version='native/1'), dict(extra=True), dict(worker_model='bad/..'), dict(worker_model='bad/unknown')]:
            self.assertFalse(configured_policy(dict(policy, **change)))

    def test_wrong_release_stops_at_health(self):
        with tempfile.TemporaryDirectory() as root, patch('profile.http.client.HTTPConnection') as connection:
            grant = Path(root) / 'grant.json'
            grant.write_text(json.dumps(dict(client='multica', instance='demo', protocol='swarm/4',
                                              token='demo', address='127.0.0.1:1')))
            grant.chmod(0o600)
            health = dict(client='multica', instance='demo', protocol='swarm/4', demo=False,
                          capabilities=['projects', 'runs', 'delivery', 'submit'],
                          adapters=dict(commander='codex', worker='jcode', provider='native'),
                          routing_policy=dict(controller_group='group/swarm-controller', worker_group='group/swarm-worker',
                                              controller_model='demo/plan', worker_model='demo/task', classifier='swarm/task-v1',
                                              policy_version='native/3', stays='turn', effort='auto', routing='order'))
            reply = connection.return_value.getresponse.return_value
            reply.status = 200
            for change in [{}, dict(version='4.0.0-alpha.2'), dict(version='4.0.0-alpha.4')]:
                with self.subTest(change=change):
                    connection.reset_mock()
                    reply.read.side_effect = [json.dumps(dict(health, **change)).encode(), b'[]']
                    with self.assertRaises(SystemExit):
                        scoped_goal(dict(runtime_grant=str(grant)), dict(project='demo', base='demo'), 'id', None, None)
                    self.assertEqual([c.args[:2] for c in connection.return_value.request.call_args_list], [('GET', '/v1/health')])

    def test_blocked_model_is_a_terminal_opencode_error_not_a_delivery(self):
        row = dict(id='a'*24, state='blocked', model_failure='quota_exhausted', reason='PRIVATE')
        event = blocked_event('ses_test', row)
        self.assertEqual(event['type'], 'error')
        self.assertEqual(event['sessionID'], 'ses_test')
        self.assertEqual(event['error']['data']['message'], 'SWARM_BLOCKED model_failure=quota_exhausted')
        error = blocked_event('ses_test', dict(row, model_failure='responses_required'))
        self.assertEqual(error['error']['data']['message'], 'SWARM_BLOCKED model_failure=responses_required')
        for code in ('classification_failed', 'PRIVATE', 'quota_exhausted\nSWARM_OK', None, {}):
            message = json.dumps(blocked_event('ses_test', dict(row, model_failure=code)))
            self.assertNotIn('PRIVATE', message)
            self.assertNotIn('SWARM_OK', message)
            self.assertIn('unresolved', message)

    def test_explicit_host_and_model_requirements_before_setup(self):
        script = Path(__file__).resolve().with_name('lab.py')
        with tempfile.TemporaryDirectory() as root:
            def invoke(*flags):
                return subprocess.run([sys.executable, '-B', script, '.', *flags],
                                      cwd=root, env={'PATH': root}, text=True, capture_output=True, timeout=5)

            for flags, expected in [
                (['--interop'], 'omit --interop'),
                (['--goal'], 'Missing Goal tools'),
                (['--cancel-goal'], 'Missing Goal tools'),
                (['--live-goal', 'out'], 'Missing Goal tools'),
                (['--interop', '--live-goal', 'out'], 'not allowed'),
                (['--live', 'out'], 'unrecognized arguments'),
            ]:
                with self.subTest(flags=flags):
                    result = invoke(*flags)
                    self.assertEqual(result.returncode, 2, result.stderr)
                    self.assertIn(expected, result.stderr)
                    self.assertFalse(result.stdout)
                    self.assertFalse(list(Path(root).iterdir()))


class History(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_GET(self):
        if (self.path != '/api/issues/demo/comments'
                or self.headers.get('X-Workspace-ID') != 'lab'
                or self.headers.get('Authorization') != 'Bearer mat_fixture'):
            self.send_error(403)
            return
        status, headers, body = self.server.response
        self.send_response(status)
        for key, value in headers.items():
            self.send_header(key, value)
        self.end_headers()
        self.wfile.write(body)


class ReceiptTest(unittest.TestCase):
    def setUp(self):
        self.host = ThreadingHTTPServer(('127.0.0.1', 0), History)
        self.addCleanup(self.host.server_close)
        Thread(target=self.host.serve_forever, args=(.02,), daemon=True).start()
        self.addCleanup(self.host.shutdown)
        self.cfg = dict(server=f'http://127.0.0.1:{self.host.server_port}', workspace='lab', agent='agent')
        self.old = dict(issue_id='demo', author_type='agent', author_id='agent',
                        source_task_id='original', content='verified result',
                        created_at=(datetime.now(timezone.utc) - timedelta(days=8)).isoformat())

    def lookup(self, rows, headers=None, status=200):
        self.host.response = status, headers or {}, json.dumps(rows).encode()
        with patch.dict(os.environ, MULTICA_TOKEN='mat_fixture'):
            return previous_receipt(self.cfg, 'demo', self.old['content'])

    def test_expired_server_key_still_reuses_original_agent_receipt(self):
        copied = dict(self.old, author_type='member', author_id='member')
        self.assertEqual(self.lookup([copied, self.old]), self.old)
        self.assertIsNone(self.lookup([copied]))
        self.assertIsNone(self.lookup([]))

    def test_ambiguous_or_incomplete_history_stops_the_write(self):
        for fields in ({'X-Comments-Truncated': 'true'}, {'X-Multica-Next-Before': 'cursor'},
                       {'X-Multica-Next-Before-Id': 'cursor'}, {'Content-Length': '12'}):
            with self.subTest(fields=fields), self.assertRaises(SystemExit):
                self.lookup([], fields)
        for rows in (None, {}, [None], [self.old, self.old], [dict(self.old, issue_id='other')],
                     [dict(self.old, source_task_id=None)], [dict(self.old, content_truncated=True)],
                     [dict(self.old, content='', deleted_at='yesterday')]):
            with self.subTest(rows=rows), self.assertRaises(SystemExit):
                self.lookup(rows)
        with self.assertRaises(SystemExit):
            self.lookup([], status=401)


if __name__ == '__main__':
    unittest.main()
