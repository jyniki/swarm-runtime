#!/usr/bin/env python3
"""Exercise installed Multica CLI and source adapter against a loopback fixture."""
import http.server,json,subprocess,threading,tempfile,os,uuid
from pathlib import Path
wid,pid,iid=[str(uuid.uuid4()) for _ in range(3)]
class Fixture(http.server.BaseHTTPRequestHandler):
    def log_message(self,*args):pass
    def do_GET(self):
        if not self.path.startswith('/api/issues/'+iid):self.send_error(404);return
        self.send_response(200);self.send_header('Content-Type','application/json');self.end_headers()
        self.wfile.write(json.dumps(dict(id=iid,project_id=pid,title='synthetic',workspace_id=wid)).encode())
with tempfile.TemporaryDirectory() as tmp,http.server.ThreadingHTTPServer(('127.0.0.1',0),Fixture) as server:
    threading.Thread(target=server.serve_forever,daemon=True).start()
    env=dict(PATH=os.environ['PATH'],HOME=tmp,XDG_CONFIG_HOME=tmp,MULTICA_TOKEN='mul_'+'a'*48,MULTICA_SERVER_URL='http://127.0.0.1:'+str(server.server_port),MULTICA_WORKSPACE_ID=wid,HTTPS_PROXY='http://127.0.0.1:1',NO_PROXY='127.0.0.1')
    try:
        data=json.loads(subprocess.check_output(['python3',str(Path(__file__).resolve().with_name('workbench.py')),'multica',iid,'--environment',wid],env=env,cwd=tmp,text=True,timeout=10))
        assert data['project_hint']==pid and json.loads(data['ref'])==[wid,'issue',iid]
        print('PASS: Multica CLI / local simulated issue API / bridge')
    finally:server.shutdown()
