#!/usr/bin/env python3
"""Opt-in live model test, two tasks and an optional transfer. Keeps a review worktree."""
import argparse,json,shutil,socket,subprocess,sys,tempfile,time
from pathlib import Path
from fixture import binary, fixture_env
p=argparse.ArgumentParser(description=__doc__)
p.add_argument('--execute',action='store_true',required=True,help='use configured model accounts for this test')
p.add_argument('--transfer',action='store_true',help='switch from Codex to Claude Code during execution')
p.add_argument('--bin');a=p.parse_args()
exe=binary((shutil.which(a.bin) or a.bin) if a.bin else None)
src=Path(__file__).resolve().parents[1];root=Path(tempfile.mkdtemp(prefix='swarm-accept-',dir=src.parent));repo=root/'sample';repo.mkdir()
with socket.socket() as sock:
    sock.bind(('127.0.0.1',0));port=sock.getsockname()[1]
env=fixture_env(root,root/'data',port,live=True)
def cmd(*args):return subprocess.check_output(args,env=env,cwd=repo,text=True,timeout=40).strip()
cmd('git','init','-q');(repo/'verify.py').write_text('from double import double\nfrom square import square\nfor i in range(-10,11):\n assert double(i)==i*2 and square(i)==i*i\nprint("42 checks passed")\n')
cmd('git','add','verify.py');cmd('git','-c','core.hooksPath=/dev/null','-c','commit.gpgsign=false','-c','user.name=Fixture','-c','user.email=fixture@example.invalid','commit','-qm','sample')
cmd(exe,'init','--project',repo,'--routing',src/'examples/routing.json');cf=root/'data/config.json';c=json.loads(cf.read_text());c.update(roots=[],worktrees=str(root/'trees'),workspace='layerfs',checks={'verify':[sys.executable,'-B','verify.py']},require_checks=True,project_checks={'sample':['verify']},jcode_tools='write',max_inference_requests=12,timeout_seconds=150);cf.write_text(json.dumps(c))
print('Test data:',root);proc=subprocess.Popen([exe,'serve'],cwd=root,env=env)
try:
    for _ in range(150):
        if proc.poll() is not None:raise RuntimeError('daemon stopped')
        try:
            with socket.create_connection(('127.0.0.1',port),timeout=.15):break
        except OSError:time.sleep(.1)
    goal='Implement exactly two independent parallel Python tasks with no imports: create double.py containing def double(x) returning 2*x, and square.py containing def square(x) returning x*x. One task per file, use write exactly once per file. No other changes.'
    rid=json.loads(cmd(exe,'run','--project','sample','--mode','local','--acceptance','42 assertions in verify.py, no other files',goal))['id'];switched=False
    for _ in range(800):
        result=json.loads(cmd(exe,'inspect',rid))
        if a.transfer and not switched and result['phase']=='execute' and result['state']=='running':
            cmd(exe,'switch',rid,'claude-code');switched=True
        if result['state'] in ('blocked','ready','paused','cancelled'):break
        time.sleep(.5)
    if result['state']!='ready' or (a.transfer and result['request']['commander']!='claude-code'):raise RuntimeError(result.get('reason','transfer was not completed'))
    assert not cmd('git','status','--porcelain')
    assert '42 checks passed' in subprocess.check_output([sys.executable,'-B','verify.py'],cwd=result['delivery'],text=True,env=env)
    print('Verified',rid,result['delivery'])
finally:
    proc.terminate();proc.wait(timeout=75)
