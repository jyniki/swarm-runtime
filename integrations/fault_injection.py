#!/usr/bin/env python3
"""Crash the actual coordinator. No paid models, product configurations or external repo required."""
import argparse
import contextlib
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time


def until(check, seconds=12):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        value = check()
        if value:
            return value
        time.sleep(.08)
    raise TimeoutError(f'condition not observed after {seconds}s')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('binary', nargs='?', type=Path, default=Path('bin/swarmctl'))
    exe = parser.parse_args().binary.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix='swarm-fault-') as tmp, contextlib.ExitStack() as stack:
        root = Path(tmp).resolve()
        repo = root / 'demo'
        repo.mkdir()
        state = root / 'state'
        marker, late = root / 'started', root / 'late'
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            addr = '127.0.0.1:' + str(sock.getsockname()[1])
        env = dict(PATH=os.environ['PATH'], HOME=str(root), SWARM_HOME=str(state),
                   SWARM_ADDR=addr, GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL='/dev/null')

        def command(*args, data=None, success=True):
            p = subprocess.run(args, cwd=repo, env=env, capture_output=True, text=True,
                               timeout=12, input=data)
            if (p.returncode == 0) != success:
                raise RuntimeError((args[1:3], p.returncode, p.stderr[:240]))
            return p.stdout

        def cli(*args, data=None):
            return json.loads(command(exe, *args, data=data))

        def shutdown(p):
            if p.poll() is None:
                p.terminate()
                try:
                    p.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait(timeout=3)

        def start():
            p = subprocess.Popen([exe, 'serve'], cwd=repo, env=env)
            stack.callback(shutdown, p)

            def listening():
                if p.poll() is not None:
                    raise RuntimeError('coordinator exited')
                try:
                    with socket.create_connection(('127.0.0.1', int(addr.split(':')[1])), timeout=.2):
                        return True
                except OSError:
                    return False
            until(listening)
            return p

        command('git', 'init', '-q')
        (repo/'seed').write_text('baseline')
        command('git', 'add', 'seed')
        command('git', '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgsign=false',
                '-c', 'user.name=demo', '-c', 'user.email=demo@example.invalid', 'commit', '-qm', 'base')
        command(exe, 'init', '--project', str(repo))
        cfg = state / 'config.json'
        c = json.loads(cfg.read_text())
        # The child attempts a delayed write after the coordinator is killed.
        # A detached orphan outside the guard's group would leave a marker.
        worker = ('import os,sys,time,pathlib; '
                  'pathlib.Path(sys.argv[1]).write_text(str(os.getpid())); '
                  'time.sleep(6); pathlib.Path(sys.argv[2]).write_text("orphan survived")')
        c.update(worktrees=str(root/'trees'), workspace='git', timeout_seconds=20,
                 actions={'slow': [sys.executable,'-I','-B','-c',worker,str(marker),str(late)]})
        cfg.write_text(json.dumps(c))
        first = start()
        request = json.dumps(dict(project='demo', mode='local', commander='manual', goal='fault test',
                                  tasks=[dict(id='write', goal='guard', action='slow')]))
        rid = cli('submit','-','--key','fault-event',data=request)['id']
        until(marker.is_file)
        began = time.monotonic()
        pre = cli('maintenance','leases','--run',rid)['attempts'][0]
        assert pre['lease_state']=='live', pre
        beat = pre['lease']['heartbeat']
        until(lambda: cli('maintenance','leases','--run',rid)['attempts'][0]['lease']['heartbeat']!=beat,5)
        first.kill()
        first.wait(timeout=4)
        start()
        recovered = cli('inspect',rid)
        assert recovered['state']=='blocked' and recovered['attempts'][0]['status']=='unknown'
        assert len(recovered['attempts'])==1
        assert cli('submit','-','--key','fault-event',data=request)['id']==rid
        command(exe,'retry',rid,'write',success=False)
        preview = cli('maintenance','preview','--run',rid)
        assert preview['read_only'] and preview['unknown']==1
        item = preview['attempts'][0]
        assert item['disposition']=='protect-in-flight-or-unknown', item
        assert Path(item['workspace']).is_dir()
        report = json.loads(command(exe,'maintenance','doctor','--run',rid,success=False))
        assert report['sqlite_quick_check']=='ok'
        remaining = began + 6.25 - time.monotonic()
        if remaining > 0:
            time.sleep(remaining)
        assert not late.exists(), 'worker continued writing after coordinator SIGKILL'
        assert not command('git','status','--porcelain')
        attempt = recovered['attempts'][0]['id']
        cli('reconcile',rid,attempt,'confirmed-inactive')
        assert cli('inspect',rid)['state']=='blocked'
        assert cli('maintenance','doctor','--run',rid)['unknown']==0
        print('PASS: heartbeat renewed, SIGKILL stopped worker, unknown result blocked, '
              'redelivery deduplicated, preview preserved evidence, original checkout clean')


if __name__ == '__main__':
    main()
