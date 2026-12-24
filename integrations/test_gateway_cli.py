import contextlib
import http.server
import json
import os
from pathlib import Path
import signal
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest

import gateway_check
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
                self.assertTrue((cfg.parent/'gateway.blocked').is_file())
            self.check_restart()
            self.check_recovery(cfg.parent, marker)
            self.assertEqual(posts, [])

    def check_restart(self):
        repo = self.root/'demo'
        repo.mkdir()
        env = dict(self.env, SWARM_ADDR=f'127.0.0.1:{gateway_check.port()}',
                   GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1')
        (self.tools/'git').symlink_to(shutil.which('git'))

        def run(*args, check=True):
            return subprocess.run(args, cwd=repo, env=env, check=check, timeout=10,
                                  capture_output=True, text=True)

        run('git', 'init', '-q')
        run('git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid',
            'commit', '--allow-empty', '-qm', 'baseline')
        run(BINARY, 'project', 'add', 'demo', str(repo))
        boots = set()
        for _ in range(2):
            with gateway_check.service([BINARY, 'serve'], env, repo, env['SWARM_ADDR']):
                health = json.loads(run(BINARY, 'health').stdout)
                boots.add(health['coordinator']['boot_id'])
                result = run(BINARY, 'run', '--project', 'demo', '--key', 'blocked-demo', 'inspect', check=False)
                self.assertEqual(result.returncode, 1)
                self.assertIn('unavailable', result.stderr)
                self.assertFalse(json.loads(run(BINARY, 'list').stdout))
                self.assertTrue(json.loads(run(BINARY, 'route-check').stdout)['ok'])
        self.assertEqual(len(boots), 2)
        self.assertEqual(run('git', 'status', '--porcelain').stdout, '')

    def check_recovery(self, home, marker):
        blocked = home/'gateway.blocked'
        configured = [*self.cmd, '--configured']
        marker.unlink()
        self.python.write_text(f"#!/bin/sh\n/bin/cat >/dev/null\necho ready > '{marker}'\nexec /bin/sleep 30\n")
        with subprocess.Popen(configured, env=self.env, cwd=self.root, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE) as first:
            try:
                for _ in range(200):
                    if marker.exists() or first.poll() is not None:
                        break
                    time.sleep(.025)
                self.assertTrue(marker.exists())
                second = subprocess.run(configured, env=self.env, cwd=self.root, capture_output=True, timeout=5)
                self.assertEqual(second.returncode, 1)
                self.assertEqual(json.loads(second.stdout)['failures'], ['gateway_check_in_progress'])
            finally:
                first.terminate()
                stdout, _ = first.communicate(timeout=5)
            self.assertEqual(json.loads(stdout)['failures'], ['cancelled'])
        self.assertTrue(blocked.is_file())
        rows = []
        for group, model in gateway_check.MODELS.items():
            for level, stream in gateway_check.REPLAY_CASES:
                normal = isinstance(level, int)
                calls = [('jev-latest', None)]
                if normal:
                    calls.append((model.split('/')[1], gateway_check.TARGETS[level-1]))
                row = gateway_check.assess_replay(group, level, calls, 200 if normal else 503,
                                                  ['ok'] if normal else [], stream)
                endpoint = '/v1/responses' if group.endswith('controller') else '/v1/chat/completions'
                rows.append(dict(row, gateway='magpie 0.1.1', endpoint=endpoint))
        payload = json.dumps(dict(models='synthetic', passed=True, offline_routing=rows, failures=[]))
        self.python.write_text(f"#!/bin/sh\n/bin/cat >/dev/null\necho '{payload}'\n")
        for cmd in (self.cmd, configured):
            result = subprocess.run(cmd, env=self.env, cwd=self.root, capture_output=True, timeout=15)
            self.assertEqual(result.returncode, 0, result.stdout[:300])
            self.assertEqual(blocked.exists(), cmd == self.cmd)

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
