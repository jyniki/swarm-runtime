#!/usr/bin/env python3
"""Launch a private, disposable Swarm demo and expose scoped MCP launchers."""
import argparse
import contextlib
import json
import os
from pathlib import Path
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import time

BASE = Path(__file__).resolve().parent


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true', help='Run an Orca-shaped MCP check then exit')
    parser.add_argument('--bin', type=Path, default=BASE.parents[1]/'bin/swarmctl')
    args = parser.parse_args()
    ctl = args.bin.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix='swarm-pilot-') as tmp:
        root = Path(tmp).resolve()
        repo = root/'demo'
        shutil.copytree(BASE/'app', repo)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            addr = '127.0.0.1:' + str(sock.getsockname()[1])
        env = dict(HOME=str(root), PATH=os.environ['PATH'], SWARM_HOME=str(root/'state'),
                   SWARM_ADDR=addr, GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL='/dev/null')

        def run(*argv, payload=None):
            return subprocess.check_output(argv, env=env, cwd=repo, text=True, input=payload, timeout=20)

        run('git', 'init', '-q')
        run('git', 'add', '--', 'verify.py', 'intervals.py')
        run('git', '-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid',
            '-c', 'core.hooksPath=/dev/null', 'commit', '-qm', 'swarm demo')
        run(ctl, 'init', '--project', repo)
        config = root/'state/config.json'
        cfg = json.loads(config.read_text())
        commands = {'verify':[sys.executable, '-I', '-B', '-c',
                    'import sys, runpy; sys.path.insert(0,"."); runpy.run_path("verify.py")']}
        cfg.update(roots=[], demo_sessions=True, actions=commands, checks=commands,
                   workspace='git', worktrees=str(root/'trees'), require_checks=True)
        config.write_text(json.dumps(cfg))
        proc = subprocess.Popen([ctl, 'serve'], cwd=root, env=env)
        try:
            for _ in range(70):
                if proc.poll() is not None:
                    raise RuntimeError('demo coordinator failed')
                try:
                    with socket.create_connection(('127.0.0.1', int(addr.split(':')[1])), timeout=.15):
                        break
                except OSError:
                    time.sleep(.1)
            else:
                raise TimeoutError('demo startup')
            for source in ('orca','multica'):
                wrapper = root/(source+'-swarm-mcp')
                wrapper.write_text('#!/bin/sh\nexec '+shlex.join(['/usr/bin/env', '-i',
                    *[k+'='+v for k,v in env.items()], str(ctl), 'demo-mcp',source,'lab'])+'\n')
                wrapper.chmod(0o700)
                print(source, str(wrapper), flush=True)
            if args.check:
                def tool(name):
                    request=dict(jsonrpc='2.0', id=1, method='tools/call',
                                 params=dict(name=name, arguments={'conversation':'pilot-test'}))
                    result=json.loads(run(root/'orca-swarm-mcp', payload=json.dumps(request)+'\n'))['result']
                    if result['isError']:
                        raise RuntimeError(result)
                    return json.loads(result['content'][0]['text'])
                rid=tool('demo_start')['run_id']
                for _ in range(60):
                    view=tool('demo_status')
                    if view['verified']:
                        if view['run_id']!=rid or tool('demo_start')['run_id']!=rid:
                            raise RuntimeError('duplicate run')
                        print('PASS: MCP started and resumed one synthetic run; verified=True')
                        return
                    time.sleep(.15)
                raise RuntimeError(view)
            print('Demo only. Keep this process open; Ctrl+C removes this session and its temporary launchers.',flush=True)
            with contextlib.suppress(KeyboardInterrupt):
                proc.wait()
        finally:
            if proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=35)


if __name__=='__main__':
    main()
