"""Offline-only CLI and catalog for synthetic controller/worker checks."""

import http.server
import json
import os
import threading

MODELS = {
    "group/swarm-controller": "openai/gpt-6.3-astra",
    "group/swarm-worker": "deepseek/deepseek-flash",
}


def catalog():
    return {
        "object": "list",
        "data": [
            {"id": name, "object": "model", "reasoning_levels": ["low", "high"]}
            for name in (*MODELS, *MODELS.values())
        ],
    }


def install(root, env):
    bin_dir = root / "mock-magpie"
    bin_dir.mkdir()
    shim = bin_dir / "magpie"
    shim.write_text("""#!/bin/sh
case "$1" in
 --version) echo 'magpie synthetic';;
 provider)
  case "$2" in
   fallback) test "$#" = 3 || exit 2; echo "$3 has no fallback · magpie provider fallback $3 <provider/model>…";;
   openai) echo 'errors pass';;
   jevgo) echo 'models 1 exposed of 0 from models.dev'; echo '   jevgo/jev-latest';;
   *) exit 3;;
  esac;;
 agent) echo '{"model":"group/swarm-controller","files":[{"path":".codex/magpie-models.json","content":"{\\"models\\":[{\\"slug\\":\\"group/swarm-controller\\",\\"default_reasoning_level\\":\\"low\\"}]}"}]}';;
 group)
  case "$2" in
   swarm-controller) model=openai/gpt-6.3-astra;;
   swarm-worker) model=deepseek/deepseek-flash;;
   *) exit 3;;
  esac
  printf '%s group/%s\\nrouting order\\nstays turn\\nmodels 1 %s\\neffort auto\\nclassifier jevgo/jev-latest\\n' "$2" "$2" "$model";;
 *) exit 4;;
esac
""")
    shim.chmod(0o700)
    env["PATH"] = str(bin_dir) + os.pathsep + env["PATH"]


class Controller(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.path != "/v1/models":
            self.send_error(404)
            return
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps(catalog()).encode())

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path != "/v1/responses" or body["model"] != "group/swarm-controller":
            self.send_error(400)
            return
        self.send_response(200)
        self.send_header("X-Magpie-Classifier-Status", "ok")
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"model":"gpt-6.3-astra","id":"stub-response","status":"completed","output":[{"content":[{"type":"output_text","text":"ok"}]}]}\n')


def controller(stack):
    server = stack.enter_context(http.server.ThreadingHTTPServer(("127.0.0.1", 0), Controller))
    threading.Thread(target=server.serve_forever, daemon=True).start()
    stack.callback(server.shutdown)
    return f"http://127.0.0.1:{server.server_port}/v1"
