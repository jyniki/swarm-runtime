#!/usr/bin/env python3
"""Build an old synthetic state, migrate it, then verify an offline restore."""
import json
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile
from install_demo import install

if len(sys.argv) != 2:
    raise SystemExit('Pass the previous demo-capable binary (from be8ee72)')
old = Path(sys.argv[1]).resolve(strict=True)
new = Path(__file__).resolve().parents[2]/'bin/swarmctl'
if not __debug__:
    raise SystemExit('Do not disable checks')
if old.samefile(new) or old.read_bytes()==new.read_bytes():
    raise SystemExit('Upgrade requires distinct binaries: previous demo build and new candidate')
with tempfile.TemporaryDirectory(prefix='demo-upgrade-') as t:
    base = Path(t)/'demo-install'
    launcher = install(base, old)
    state = base/'state'
    def rpc(op):
        payload = dict(jsonrpc='2.0', id=8, method='tools/call',
                       params=dict(name=op, arguments=dict(conversation='migration-test')))
        result = json.loads(subprocess.check_output([launcher], input=json.dumps(payload)+'\n', text=True,timeout=30))['result']
        assert not result['isError']
        view=json.loads(result['content'][0]['text'])
        assert view['verified']
        return view['run_id']
    def audit(expect):
        with sqlite3.connect('file:'+str(state/'state.db')+'?mode=ro',uri=True) as db:
            assert db.execute('pragma quick_check').fetchone()[0]=='ok'
            assert db.execute('select count(*) from runs').fetchone()[0]==1
            exists=db.execute("select count(*) from sqlite_master where name='session_history'").fetchone()[0]
            assert exists==expect, f"expected session_history={expect}, observed {exists}"
            if exists:assert db.execute('select run from session_history').fetchall()==[(rid,)]
        db.close()
    rid=rpc('demo_start');audit(0)
    shutil.copytree(state,base/'offline')
    shutil.copyfile(new,base/'swarmctl')
    assert rpc('demo_status')==rid and rpc('demo_start')==rid
    audit(1)
    state.rename(base/'upgraded');(base/'offline').rename(state)
    shutil.copyfile(old,base/'swarmctl')
    assert rpc('demo_status')==rid
    audit(0)
    print('PASS: original binding -> updated session history -> offline rollback; one Run, unchanged ID, SQLite OK')
