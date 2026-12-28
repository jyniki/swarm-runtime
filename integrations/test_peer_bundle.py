"""Run the peer fixture lifecycle locally, including lost SSH replies."""

import contextlib
import io
import json
from pathlib import Path
import shutil
import subprocess
import sys
import unittest
from unittest.mock import patch

import peer_bundle as peer


class PeerBundleTest(unittest.TestCase):
    def setUp(self):
        self.out, self.err = io.StringIO(), io.StringIO()
        self.calls = 0
        self.local = None
        self.remote = None
        self.inject = lambda: None
        self.exercise = self.complete
        self.addCleanup(self.discard)

    def discard(self):
        for path in (self.local, self.remote):
            if path and path.is_dir() and not path.is_symlink():
                shutil.rmtree(path)

    def complete(self, local, exe, peer_info):
        self.local = local
        self.assertEqual(Path(peer_info[1]), self.remote)
        jobs = self.remote / 'state/node-jobs'
        jobs.mkdir(mode=0o700)
        for name, commit in [('a', '1'), ('b', '2')]:
            job = jobs / name
            job.mkdir(mode=0o700)
            result = dict(git_ref='refs/swarm/candidates/' + name, commit=commit, passed=True)
            receipt = job / 'receipt.json'
            receipt.touch(mode=0o600)
            receipt.write_text(json.dumps(dict(ID=name, Result=result, Error='')))
        return {'api': {'ref': 'refs/swarm/candidates/a', 'commit': '1'}}

    def transport(self, host):
        self.calls += 1
        self.assertEqual(host, 'demo')
        if not self.remote:
            start = json.loads(self.err.getvalue().splitlines()[0])
            self.assertEqual(start['host'], host)
            self.assertRegex(start['remote'], r'^/tmp/swarm-bundle-[a-f0-9]{32}$')
            remote = Path(start['remote'])
            self.assertFalse(remote.exists())
            self.remote = remote
        self.inject()
        return [sys.executable, '-I', '-B', '-c', 'import os, sys; os.umask(0o002); exec(sys.stdin.read())']

    def invoke(self, *args):
        args = args or ('--bin', sys.executable, '--release', 'abc1234', '--peer-sha256', '1' * 64)
        with contextlib.redirect_stdout(self.out), contextlib.redirect_stderr(self.err), \
                patch.object(sys, 'argv', ['peer_bundle', '--host', 'demo', *args]), \
                patch.object(peer, 'ssh', self.transport), patch.object(peer, 'exercise', self.exercise), \
                patch.object(peer, 'SETUP', "(root/'state').mkdir(mode=0o700)\nprint('a'*40)\n"), \
                patch.object(peer, 'VERIFY', '''print('{"refs/swarm/candidates/a":"1","refs/swarm/candidates/b":"2"}')'''):
            peer.main()

    def failure(self):
        with self.assertRaises(SystemExit) as exc:
            self.invoke()
        self.assertEqual(exc.exception.code, 1)
        self.assertFalse(self.out.getvalue())
        self.assertNotIn('private-data', self.err.getvalue())
        return json.loads(self.err.getvalue().splitlines()[-1])

    def test_bootstrap_timeout_then_cleanup_disconnect(self):
        def fault():
            if self.calls == 1:
                raise subprocess.TimeoutExpired(['private-data'], 25)
            raise subprocess.CalledProcessError(255, ['private-data'])
        self.inject = fault
        result = self.failure()
        self.assertEqual((result['stage'], result['error'], result['timeout']), ('setup', 'TimeoutExpired', 25))
        self.assertEqual(result['cleanup_error']['exit'], 255)
        self.assertTrue(result['reconcile'])
        self.assertEqual(self.calls, 2)

    def test_setup_reply_lost_after_completion(self):
        original = subprocess.check_output
        def lose(*args, **kwargs):
            reply = original(*args, **kwargs)
            if self.calls == 1:
                raise subprocess.TimeoutExpired('ssh', 25)
            return reply
        with patch.object(subprocess, 'check_output', lose):
            result = self.failure()
        self.assertEqual(result['cleanup'], 'removed')
        self.assertFalse(result['reconcile'])
        self.assertFalse(self.remote.exists())

    def test_unknown_execution_preserves_journals_and_inspection_never_dispatches(self):
        def lost(*args):
            self.complete(*args)
            (self.local / 'journal').touch()
            (self.remote / 'state/node-jobs/b/receipt.json').unlink()
            raise AssertionError('private-data')
        self.exercise = lost
        result = self.failure()
        self.assertEqual(result['stage'], 'exercise')
        self.assertTrue((Path(result['local']) / 'journal').exists())
        self.assertEqual(self.calls, 1)
        self.invoke('--inspect', str(self.remote))
        counts = json.loads(self.out.getvalue())
        self.assertEqual((counts['jobs'], counts['receipts']), (2, 1))
        self.assertEqual(self.calls, 2)
        self.assertTrue(self.remote.is_dir())

    def test_marker_replaced(self):
        def replace():
            if self.calls == 3:
                (self.remote / 'marker').write_text('0' * 64)
        self.inject = replace
        self.assertTrue(self.failure()['reconcile'])
        self.assertTrue(self.remote.exists())

    def test_incomplete_setup_cannot_be_removed(self):
        with patch.object(peer, 'peer_runner', return_value="raise SystemExit(7)\n"):
            result = self.failure()
        self.assertEqual((result['exit'], result['cleanup_error']['exit']), (7, 1))
        self.assertTrue(self.remote.exists())

    def test_inspect_rejects_other_paths_before_ssh(self):
        with self.assertRaises(SystemExit):
            self.invoke('--inspect', '/tmp/swarm-bundle-' + 'a' * 32 + '/..')
        self.assertEqual(self.calls, 0)

    def test_marker_symlink(self):
        def replace():
            if self.calls == 3:
                marker = self.remote / 'marker'
                marker.rename(self.remote / 'saved')
                marker.symlink_to('saved')
        self.inject = replace
        self.assertTrue(self.failure()['reconcile'])
        self.assertTrue(self.remote.exists())

    def test_unfinished_job_blocks_cleanup(self):
        def race():
            if self.calls == 3:
                (self.remote / 'state/node-jobs/c').mkdir(mode=0o700)
        self.inject = race
        self.assertEqual(self.failure()['stage'], 'cleanup')
        self.assertTrue(self.remote.exists())

    def test_changed_receipt_blocks_cleanup(self):
        def change():
            if self.calls == 3:
                receipt = self.remote / 'state/node-jobs/b/receipt.json'
                data = json.loads(receipt.read_text())
                data['Result']['commit'] = '3'
                receipt.write_text(json.dumps(data))
        self.inject = change
        self.assertEqual(self.failure()['stage'], 'cleanup')
        self.assertTrue(self.remote.exists())

    def test_success_requires_cleanup(self):
        self.invoke()
        self.assertTrue(json.loads(self.out.getvalue())['cleanup'])
        self.assertFalse(self.local.exists() or self.remote.exists())


if __name__ == '__main__':
    unittest.main()
