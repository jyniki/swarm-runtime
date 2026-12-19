"""Real local Runtime, deterministic synthetic workers. Never contacts a model or modifies user projects."""
import argparse
import json
from pathlib import Path
import signal
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager

from fixture import binary, fixture_env

TITLE = '区间规范化与序列化'
PROGRAMS = {
    'intervals.py': '''def normalize(pairs):
    result = []
    for start, end in sorted((min(a,b),max(a,b)) for a,b in pairs):
        if result and start <= result[-1][1]:
            result[-1] = (result[-1][0],max(result[-1][1],end))
        else:
            result.append((start,end))
    return result
''',
    'serialize.py': '''import json

def serialize(pairs):
    return json.dumps(pairs, separators=(',',':'))
''',
}
VERIFY = '''from intervals import normalize
from serialize import serialize
assert normalize([]) == []
assert normalize([(2,1),(5,3),(2,4),(-2,-4)]) == [(-4,-2),(1,5)]
assert serialize(normalize([(5,4),(1,0),(2,1)])) == '[[0,2],[4,5]]'
print('3 checks passed')
'''

@contextmanager
def demo_instance(exe, control=True, *, configure=None):
    with tempfile.TemporaryDirectory(prefix='swarm-studio-') as tmp:
        root=Path(tmp).resolve(); repo=root/'demo'; repo.mkdir(); state=root/'state'
        with socket.socket() as sock:
            sock.bind(('127.0.0.1',0)); port=sock.getsockname()[1]
        env=fixture_env(root,state,port)
        def run(*args, check=True):
            return subprocess.run(args,cwd=repo,env=env,text=True,capture_output=True,check=check,timeout=35)
        run('git','init','-q');(repo/'verify.py').write_text(VERIFY)
        run('git','add','verify.py');run('git','-c','user.name=demo','-c','user.email=demo@example.invalid','commit','-qm','baseline')
        run(exe,'init','--project',repo)
        path=state/'config.json';cfg=json.loads(path.read_text())
        actions={}
        # Both independent workers must enter the barrier before either may finish.
        for name, other, file in [('normalize','serialize','intervals.py'),('serialize','normalize','serialize.py')]:
            code=f'''from pathlib import Path
import time
Path({str(root/name)!r}).touch()
for i in range(400):
    if Path({str(root/other)!r}).exists(): break
    time.sleep(.02)
else: raise RuntimeError('workers not parallel')
Path({file!r}).write_text({PROGRAMS[file]!r})'''
            actions[name]=[sys.executable,'-B','-c',code]
        cfg.update(studio_demo=True,roots=[],worktrees=str(root/'trees'),workspace='git',actions=actions,
                   checks={'verify':[sys.executable,'-B','verify.py']},project_checks={'demo':['verify']},require_checks=True,
                   parallel=2,write_slots=2,max_inference_requests=16,max_run_seconds=300)
        path.write_text(json.dumps(cfg))
        run(exe,'studio','grant','demo',*(['--control'] if control else []))
        if configure:configure(state,repo,run)
        yield state,repo,run,env


@contextmanager
def demo(exe, control=True, *, configure=None):
    with demo_instance(exe,control,configure=configure) as (state,repo,run,env):
        p=subprocess.Popen([exe,'serve'],env=env,cwd=repo)
        try:
            for _ in range(100):
                if p.poll() is not None: raise RuntimeError('server exited')
                if run(exe,'health',check=False).returncode==0:break
                time.sleep(.05)
            else:raise RuntimeError('server unavailable')
            yield state,repo,run
        finally:
            if p.poll() is None:p.terminate()
            p.wait(timeout=15)

if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--bin',default='bin/swarmctl');parser.add_argument('--read-only',action='store_true')
    args=parser.parse_args()
    def stop(*_): raise SystemExit(0)
    signal.signal(signal.SIGTERM,stop)
    with demo(binary(args.bin),not args.read_only) as (state,repo,run):
        print(json.dumps(dict(home=str(state),address=json.loads((state/'studio.json').read_text())['address'])),flush=True)
        signal.pause()
