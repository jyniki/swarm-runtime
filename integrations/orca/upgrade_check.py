#!/usr/bin/env python3
"""Build an old synthetic state, migrate it, then verify an offline restore."""
import json
from contextlib import closing
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile
from install_demo import install

if len(sys.argv) not in (2, 3):
    raise SystemExit('Usage: upgrade_check.py PREVIOUS_DEMO_BINARY [CANDIDATE_BINARY]')
old = Path(sys.argv[1]).resolve(strict=True)
new = (Path(sys.argv[2]).resolve(strict=True) if len(sys.argv) == 3
       else Path(__file__).resolve().parents[2]/'bin/swarmctl')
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
        with closing(sqlite3.connect((state/'state.db').as_uri()+'?mode=ro',uri=True)) as db:
            assert db.execute('pragma quick_check').fetchone()[0]=='ok'
            [(run, body)] = db.execute('select id, body from runs').fetchall()
            assert run == rid
            attempts = json.loads(body)['attempts']
            assert [(a['kind'], a['status']) for a in attempts] == [('worker', 'done'), ('integration', 'done')]
            [(ref, bound)] = db.execute('select ref, run from sessions').fetchall()
            assert bound == rid
            exists=db.execute("select count(*) from sqlite_master where type='table' and name='session_history'").fetchone()[0]
            assert exists==expect, f"expected session_history={expect}, observed {exists}"
            if exists:
                assert db.execute('select ref, run from session_history').fetchall() == [(ref, rid)]
            return ref, [a['id'] for a in attempts]
    rid=rpc('demo_start')
    original = audit(0)
    shutil.copytree(state,base/'offline')
    shutil.copyfile(new,base/'swarmctl')
    assert rpc('demo_status')==rid and rpc('demo_start')==rid
    assert audit(1) == original
    state.rename(base/'upgraded');(base/'offline').rename(state)
    shutil.copyfile(old,base/'swarmctl')
    assert rpc('demo_status')==rid
    assert audit(0) == original
    print('PASS: session_history 0 -> 1 -> 0; same binding, Run, worker and integration IDs; SQLite OK')
