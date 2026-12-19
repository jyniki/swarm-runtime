"""Compare first and second checks across fresh, isolated Magpie processes."""
import argparse
import http.server
import json
import subprocess
import tempfile
import threading
import time
from pathlib import Path

from benchmark import command, env_for, service
from fixture import binary
from test_model_chain import configure_gateway


class NoInference(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.server.inference.set()
        self.send_error(403)

    def log_message(self, *args):
        pass


def sweep(exe, rounds):
    with tempfile.TemporaryDirectory(prefix='swarm-preflight-') as tmp, \
            http.server.ThreadingHTTPServer(('127.0.0.1', 0), NoInference) as upstream:
        root = Path(tmp).resolve()
        env = env_for(root)
        upstream.inference = threading.Event()
        threading.Thread(target=upstream.serve_forever, daemon=True).start()
        try:
            def cmd(*args):
                return command(list(args), env, root)

            configure_gateway(cmd, root, upstream.server_port)
            cmd(exe, 'init')
            path = root / 'state/config.json'
            cfg = json.loads(path.read_text())
            cfg['magpie'] = 'http://' + env['MAGPIE_ADDR'] + '/v1'
            path.write_text(json.dumps(cfg))
            expected = None
            passed = True
            for trial in range(rounds):
                with service(['magpie', 'serve'], env, root, env['MAGPIE_ADDR']):
                    for phase in ('cold', 'warm'):
                        start = time.monotonic()
                        proc = subprocess.run([exe, 'route-check'], env=env, cwd=root,
                                              capture_output=True, timeout=15)
                        result = json.loads(proc.stdout)
                        fingerprint = result['routing'].get('policy_fingerprint')
                        expected = expected or fingerprint
                        ok = (proc.returncode == 0 and result['route_available']
                              and bool(fingerprint) and fingerprint == expected
                              and not upstream.inference.is_set())
                        print(json.dumps(dict(trial=trial + 1, phase=phase, ok=ok,
                                              elapsed_ms=round((time.monotonic() - start) * 1000),
                                              checks=result['route_checks'], policy=fingerprint,
                                              inference=upstream.inference.is_set())), flush=True)
                        passed &= ok
            if not passed or upstream.inference.is_set():
                raise SystemExit('preflight sweep failed; see individual samples')
        finally:
            upstream.shutdown()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--bin')
    parser.add_argument('--rounds', type=int, choices=range(1, 21), default=20)
    args = parser.parse_args()
    sweep(binary(args.bin), args.rounds)
