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
        policy = dict(controller=dict(agent='codex', provider='vendor', model='vendor/owner/controller', protocol='responses'),
                      worker=dict(agent='jcode', provider='cloud', model='cloud/worker:2', protocol='chat/completions'),
                      classifier='swarm/task-v3', policy_version='native/8', effort='auto')
        self.assertTrue(configured_policy(policy))
        self.assertTrue(configured_policy(dict(policy, worker=dict(policy['worker'], protocol='responses'))))
        self.assertTrue(configured_policy(dict(policy, worker=dict(policy['worker'], protocol='messages', provider='deepseek', model='deepseek/work'))))
        self.assertFalse(configured_policy(dict(policy, controller=dict(policy['controller'], protocol='chat/completions'))))
        for change in [dict(classifier='vendor/rank'), dict(policy_version='native/6'), dict(classifier='unknown'),
                       dict(effort='low'), dict(extra=True), dict(worker=None), dict(controller='vendor/owner/controller')]:
            self.assertFalse(configured_policy(dict(policy, **change)))
        for change in [dict(agent='codex'), dict(protocol='messages'), dict(protocol='unknown'), dict(provider='vendor'), dict(model='vendor/work'),
                       dict(model='cloud/..'), dict(model='cloud/unknown'), dict(model='Group/x', provider='Group'),
                       dict(model='UNKNOWN/x', provider='UNKNOWN'), dict(model=None), dict(extra=True)]:
            self.assertFalse(configured_policy(dict(policy, worker=dict(policy['worker'], **change))))

    def test_incompatible_service_stops_at_health(self):
        with tempfile.TemporaryDirectory() as root, patch('profile.http.client.HTTPConnection') as connection:
            grant = Path(root) / 'grant.json'
            grant.write_text(json.dumps(dict(client='multica', instance='a'*24, protocol='swarm/6',
                                              token='demo', address='127.0.0.1:1')))
            grant.chmod(0o600)
            coordinator = dict(owner='local', generation=1, boot_id='b'*24)
            health = dict(version='4.0.0-alpha.8', coordinator=coordinator, client='multica', instance='a'*24, protocol='swarm/6', demo=False,
                          capabilities=['projects', 'runs', 'delivery', 'submit'],
                          adapters=dict(commander='codex', worker='jcode', provider='native'),
                          routing_policy=dict(controller=dict(agent='codex', provider='demo', model='demo/plan', protocol='responses'),
                                              worker=dict(agent='jcode', provider='demo', model='demo/task', protocol='chat/completions'),
                                              classifier='swarm/task-v3', policy_version='native/8', effort='auto'))
            reply = connection.return_value.getresponse.return_value
            reply.status = 200
            for change in [dict(version=None), dict(version='4.0.0-alpha.7'), dict(version='4.0.0-alpha.9'),
                           dict(routing_policy=dict(health['routing_policy'], policy_version='native/6')),
                           dict(running=True), dict(coordinator=None), dict(coordinator=dict(coordinator, extra=True)),
                           dict(coordinator=dict(coordinator, generation=2**64)), dict(coordinator=dict(coordinator, generation=True)), dict(coordinator=dict(coordinator, generation=0)),
                           dict(coordinator=dict(coordinator, boot_id='invalid')), dict(coordinator=dict(coordinator, owner='')),
                           dict(capabilities=health['capabilities']+['submit']), dict(capabilities=health['capabilities']+[None])]:
                with self.subTest(change=change):
                    connection.reset_mock()
                    reply.read.side_effect = [json.dumps({k:v for k,v in dict(health, **change).items() if v is not None}).encode(), b'[]']
                    with self.assertRaises(SystemExit):
                        scoped_goal(dict(runtime_grant=str(grant)), dict(project='demo', base='demo'), 'id', None, None)
                    self.assertEqual([c.args[:2] for c in connection.return_value.request.call_args_list], [('GET', '/v1/health')])

            for invalid in [b'null', b'{', json.dumps(health).replace('"owner":', '"owner":"duplicate", "owner":').encode()]:
                with self.subTest(invalid=invalid):
                    connection.reset_mock()
                    reply.read.side_effect = [invalid, b'[]']
                    with self.assertRaises(SystemExit):
                        scoped_goal(dict(runtime_grant=str(grant)), dict(project='demo', base='demo'), 'id', None, None)
                    self.assertEqual([c.args[:2] for c in connection.return_value.request.call_args_list], [('GET', '/v1/health')])

            connection.reset_mock()
            reply.read.side_effect = [json.dumps(health).encode(), b'[]']
            with self.assertRaisesRegex(SystemExit, 'unapproved project'):
                scoped_goal(dict(runtime_grant=str(grant)), dict(project='demo', base='demo'), 'id', None, None)
            self.assertEqual([c.args[:2] for c in connection.return_value.request.call_args_list],
                             [('GET', '/v1/health'), ('GET', '/v1/projects')])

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
                (['--preflight', '--goal'], 'not allowed'),
                (['--goal', '--providers', '/demo.json'], 'only with'),
                (['--expect-policy', 'a'*64], 'only with'),
                (['--preflight', '--providers', 'demo.json'], 'absolute'),
                (['--preflight', '--providers', '/a', '--providers', '/b'], 'one absolute'),
                (['--live-goal', 'out', '--providers', '/demo.json'], 'requires --expect-policy'),
                (['--live-goal', 'out', '--expect-policy', 'short'], 'policy_fingerprint'),
                (['--live', 'out'], 'unrecognized arguments'),
            ]:
                with self.subTest(flags=flags):
                    result = invoke(*flags)
                    self.assertEqual(result.returncode, 2, result.stderr)
                    self.assertIn(expected, result.stderr)
                    self.assertFalse(result.stdout)
                    self.assertFalse(list(Path(root).iterdir()))

    def test_export_preflight_and_changed_policy_stop_before_lab(self):
        script = Path(__file__).resolve().with_name('lab.py')
        tool = script.parents[2]/'bin/swarmctl'
        if not tool.is_file():
            self.skipTest('run make build for the Multica preflight check')
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            env = dict(HOME=str(root), PATH=str(root), PG_BIN=str(root), SWARM_TEST_BIN=str(tool),
                       SWARM_CONTROLLER_KEY='fixture-plan', SWARM_WORKER_KEY='fixture-work')
            for name in ('multica', 'go', 'initdb', 'pg_ctl', 'codex', 'jcode', 'git'):
                stub = root/name
                script_text = 'echo started > "$HOME/started"\nexit 1'
                if name == 'git':
                    script_text = 'if [ "$3" = rev-parse ]; then echo c0409c2666eeb36b8f8cad3ff52a5b09aa55f31b; fi'
                stub.write_text('#!/bin/sh\n' + script_text + '\n')
                stub.chmod(0o700)
            config = dict(controller='https://plan.example/v1', worker='https://worker.example/v1',
                          controller_model='lab/plan', worker_model='lab/work',
                          controller_protocol='responses', worker_protocol='chat/completions')
            export = root/'private export.json'
            export.write_text(json.dumps(config))
            export.chmod(0o600)

            def invoke(*args, code=0, source='explicit'):
                selected = ['--providers', export] if source == 'explicit' else []
                result = subprocess.run([sys.executable, '-B', script, root, *selected, *args],
                                        cwd=root, env=env, text=True, capture_output=True, timeout=15)
                self.assertEqual(result.returncode, code, result.stderr)
                self.assertFalse((root/'started').exists() or (root/'out').exists())
                for token in ('fixture-plan', 'fixture-work', 'plan.example', str(export)):
                    self.assertNotIn(token, result.stdout + result.stderr)
                report = json.loads(result.stdout)
                self.assertEqual((report['entry'], report['provider_source']), ('multica', source))
                self.assertEqual((report['runs'], report['model_requests']), (0, 0))
                return report

            first = invoke('--preflight')
            self.assertTrue(first['ready'])
            env['DEEPSEEK_API_KEY'] = 'fixture-work'
            flags = ['--worker-key-env', 'DEEPSEEK_API_KEY']
            mismatch = invoke('--preflight', *flags, code=1)
            self.assertIn('official', mismatch['setup_help']['connection'])
            export.write_text(json.dumps(dict(config, worker='https://api.deepseek.com/v1', worker_model='deepseek/work')))
            chosen = invoke('--preflight', *flags)
            self.assertTrue(chosen['ready'])
            self.assertEqual(chosen['key_sources'], dict(controller='SWARM_CONTROLLER_KEY', worker='DEEPSEEK_API_KEY'))
            args = ['--live-goal', 'out', '--expect-policy', first['policy_fingerprint']]
            export.write_text(json.dumps(dict(config, worker_model='lab/another')))
            self.assertFalse(invoke(*args, code=1)['policy_matches'])
            default = root/'.config/swarm/providers.json'
            default.parent.mkdir(parents=True)
            default.write_text(json.dumps(config))
            default.chmod(0o600)
            local = invoke('--preflight', source='default')
            self.assertTrue(local['ready'])
            self.assertEqual(local['policy_fingerprint'], first['policy_fingerprint'])
            export.unlink()
            self.assertEqual(invoke(*args, code=1)['providers'], 'missing')
            default.write_text('{}')
            self.assertFalse(invoke(*args, code=1, source='default')['ready'])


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
