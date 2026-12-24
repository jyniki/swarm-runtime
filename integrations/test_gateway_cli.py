import contextlib
import http.server
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest

import route_fixture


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

    def test_configured_missing_instance(self):
        self.cmd.append('--configured')
        result = subprocess.run(self.cmd, env=self.env, cwd=self.root, capture_output=True, timeout=5)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(json.loads(result.stdout)['failures'], ['configuration_unavailable'])
        self.assertFalse((self.root/'not-initialized').exists())

    def test_configured_service_change_discards_replay(self):
        posts = []
        drift = self.root/'drift'

        class Service(route_fixture.Controller):
            def do_GET(self):
                if not drift.exists():
                    return super().do_GET()
                data = route_fixture.catalog()
                for item in data['data']:
                    item['reasoning_levels'].append('medium')
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps(data).encode())

            def do_POST(self):
                posts.append(self.path)
                self.send_error(400)

        with contextlib.ExitStack() as stack:
            server = stack.enter_context(http.server.ThreadingHTTPServer(('127.0.0.1', 0), Service))
            threading.Thread(target=server.serve_forever, daemon=True).start()
            stack.callback(server.shutdown)
            addr = f'127.0.0.1:{server.server_port}'
            subprocess.run([BINARY, 'init'], cwd=self.root, env=self.env, check=True, capture_output=True)
            cfg = Path(self.env['SWARM_HOME'])/'config.json'
            cfg.write_text(json.dumps(json.loads(cfg.read_text()) | dict(magpie=f'http://{addr}/v1')))
            route_fixture.install(self.root, self.env)
            tool = self.root/'mock-magpie/magpie'
            status = self.root/'status'
            tool.write_text(tool.read_text().replace('magpie synthetic', 'magpie 0.1.1').replace(
                'case "$1" in', f'case "$1" in\n status) /bin/cat "{status}";;'))
            active = dict(running=True, addr=addr, url=f'http://{addr}', started='2026-12-24T11:28:47Z',
                          pid=os.getpid(), version='0.1.1', role='serve')
            self.python.unlink()
            marker = self.root/'probe'
            payload = json.dumps(dict(models='synthetic', passed=False, failures=['probe_unavailable'],
                                      group='group/swarm-controller', error='RuntimeError', offline_routing=[]))
            cases = [
                ('stopped', ':', 'gateway_identity_unavailable'),
                ('stable', ':', 'probe_unavailable'),
                ('restart', f"echo '{json.dumps(active | dict(pid=os.getpid()+1))}' > '{status}'", 'gateway_changed'),
                ('policy', f"echo changed > '{drift}'", 'gateway_changed'),
                ('binary', f"echo >> '{tool}'", 'gateway_changed'),
            ]
            for name, action, expected in cases:
                marker.unlink(missing_ok=True)
                drift.unlink(missing_ok=True)
                self.python.write_text(f"""#!/bin/sh
/bin/cat >/dev/null
echo started > '{marker}'
{action}
echo '{payload}'
exit 1
""")
                self.python.chmod(0o700)
                running = name != 'stopped'
                status.write_text(json.dumps(active | dict(running=running)))
                result = subprocess.run([*self.cmd, '--configured'], cwd=self.root, env=self.env,
                                        timeout=15, capture_output=True)
                self.assertEqual(result.returncode, 1)
                self.assertEqual(json.loads(result.stdout)['failures'], [expected], name)
                self.assertEqual(marker.exists(), running)
            self.assertEqual(posts, [])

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
