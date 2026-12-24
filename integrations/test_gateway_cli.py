import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest


class GatewayCLI(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='gateway cli ')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.tools = self.root / 'tools'
        self.tools.mkdir()
        self.python = self.tools / 'python3'
        self.python.symlink_to(sys.executable)
        self.magpie = self.tools / 'magpie'
        self.cmd = [BINARY, 'gateway-check']
        self.env = dict(PATH=str(self.tools), HOME=str(self.root), TMPDIR=str(self.root),
                        SWARM_HOME=str(self.root / 'not-initialized'), SWARM_MAGPIE_KEY='PRIVATE')

    def check_failure(self, expected):
        result = subprocess.run(self.cmd, cwd=self.root, env=self.env, capture_output=True, timeout=10)
        self.assertEqual(result.returncode, 1)
        self.assertNotIn(b'PRIVATE', result.stdout + result.stderr)
        report = json.loads(result.stdout)
        self.assertEqual(report['models'], 'synthetic')
        self.assertIs(report['passed'], False)
        self.assertEqual(report['failures'], [expected])
        self.assertEqual(report['offline_routing'], [])
        self.assertEqual(list(self.root.iterdir()), [self.tools])

    def test_no_project_or_instance(self):
        self.check_failure('probe_unavailable')
        self.python.unlink()
        self.check_failure('python_unavailable')

    def test_malformed_or_oversized_diagnostic_cannot_pass(self):
        self.python.unlink()
        for line in ["echo PRIVATE", "echo '{\"passed\":true}'", "printf '%070000d' 1"]:
            self.python.write_text('#!/bin/sh\n' + line + '\n')
            self.python.chmod(0o700)
            self.check_failure('invalid_report')

    def test_failed_diagnostic_cannot_forward_unrelated_text(self):
        self.python.unlink()
        report = dict(models='synthetic', passed=False, offline_routing=[], failures=['probe_unavailable'],
                      group='group/swarm-controller', error='FileNotFoundError')
        for change in [dict(note='PRIVATE'), dict(error='PRIVATE'), dict(failures=['PRIVATE']),
                       dict(offline_routing=[dict(model='PRIVATE')])]:
            payload = json.dumps(report | change)
            self.python.write_text(f"#!/bin/sh\necho '{payload}'\nexit 1\n")
            self.python.chmod(0o700)
            self.check_failure('invalid_report')

    def test_cancel_terminates_probe_group(self):
        started = self.root / 'started'
        self.magpie.write_text(f'''#!/bin/sh
[ -z "$SWARM_MAGPIE_KEY" ] || exit 3
[ "$HOME" != "{self.root}" ] || exit 4
/bin/sleep 20 &
echo $! > "{started}"
wait
''')
        self.magpie.chmod(0o700)
        with subprocess.Popen(self.cmd, env=self.env, cwd=self.root, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as p:
            try:
                for _ in range(200):
                    if started.exists() and started.read_text().strip() or p.poll() is not None:
                        break
                    time.sleep(.025)
                self.assertTrue(started.exists())
                pid = int(started.read_text())
                p.send_signal(signal.SIGTERM)
                out, _ = p.communicate(timeout=5)
                self.assertEqual(p.returncode, 1)
                self.assertEqual(json.loads(out)['failures'], ['cancelled'])
                for _ in range(60):
                    try:
                        os.kill(pid, 0)
                    except ProcessLookupError:
                        break
                    time.sleep(.025)
                else:
                    self.fail('probe subprocess survived cancellation')
                self.assertEqual(set(self.root.iterdir()), {started, self.tools})
            finally:
                if p.poll() is None:
                    p.kill()


if __name__ == '__main__':
    BINARY = Path(sys.argv.pop(1)).resolve(strict=True)
    unittest.main()
