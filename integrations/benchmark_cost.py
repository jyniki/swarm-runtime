#!/usr/bin/env python3
"""Aggregate sanitized attempt/call records, rejecting missing or ambiguous spend.
Input object: runs=[{id, strategy, passed, attempts, wall_s, complete_ledger}],
calls=[{run, id, kind, usd}]. All model, classifier, retry and planner fees must
be represented at the final billing edge, never at both gateways.
"""
import json
import math
from collections import defaultdict
from decimal import Decimal
from pathlib import Path
import sys


def summarize(data):
    runs={}
    for r in data['runs']:
        if not r['id'] or r['id'] in runs or type(r['passed']) is not bool or type(r['attempts']) is not int or r['attempts']<1:
            raise ValueError('invalid or duplicate run')
        if not math.isfinite(r['wall_s']) or r['wall_s']<=0:
            raise ValueError('invalid duration')
        runs[r['id']]=r
    by_id={}
    for c in data['calls']:
        if not c['id'] or c['run'] not in runs or not c['kind']:
            raise ValueError('invalid billing key')
        if c['id'] in by_id and by_id[c['id']]!=c:
            raise ValueError('conflicting billing records')
        by_id[c['id']]=c
    out={}
    for strategy in sorted({r['strategy'] for r in runs.values()}):
        batch=[r for r in runs.values() if r['strategy']==strategy]
        entries=[c for c in by_id.values() if runs[c['run']]['strategy']==strategy]
        complete=all(r.get('complete_ledger') is True for r in batch)
        known=defaultdict(Decimal)
        for c in entries:
            if c.get('usd') is None:
                complete=False;continue
            amount=Decimal(str(c['usd']))
            if not amount.is_finite() or amount<0:raise ValueError('invalid charge')
            known[c['kind']]+=amount
        success=sum(r['passed'] for r in batch)
        durations=sorted(r['wall_s'] for r in batch)
        out[strategy]=dict(runs=len(batch),passed=success,
            first_pass_rate=sum(r['passed'] and r['attempts']==1 for r in batch)/len(batch),
            p95_s=durations[math.ceil(.95*len(batch))-1],
            verified_per_hour_serial=round(3600*success/sum(durations),2),
            distinct_calls=len(entries),complete_ledger=complete,
            known_usd_by_kind={k:str(v) for k,v in known.items()},
            usd_per_pass=str(sum(known.values(),Decimal())/success) if complete and success else None)
    return out


def check():
    runs=[dict(id='a',strategy='routing',passed=True,attempts=1,wall_s=4,complete_ledger=True),
          dict(id='b',strategy='routing',passed=False,attempts=2,wall_s=10,complete_ledger=True)]
    calls=[dict(id='1',kind='worker',usd='0.12',run='a'),dict(id='2',kind='retry',usd='0.05',run='b'),
           dict(id='3',kind='classifier',usd='0.02',run='b'),dict(id='4',kind='planner',usd='0.03',run='a')]
    def row():return summarize(dict(runs=runs,calls=calls+[calls[0]]))['routing']
    assert row()['usd_per_pass']=='0.22' and row()['first_pass_rate']==.5 and row()['distinct_calls']==4
    runs[1]['complete_ledger']=False
    assert row()['usd_per_pass'] is None
    runs[1]['complete_ledger']=True;calls[3]['usd']=None
    assert row()['usd_per_pass'] is None
    calls.append(dict(calls[0],usd='0.91'))
    try:row()
    except ValueError:pass
    else:raise RuntimeError('accepted conflicting charge')
    print('PASS: charge deduplication, missing fees, failed attempts, conflicts')


if __name__=='__main__':
    if sys.argv[1:]==['--check']:check()
    elif len(sys.argv)==2:print(json.dumps(summarize(json.loads(Path(sys.argv[1]).read_text())),indent=2))
    else:raise SystemExit('usage: benchmark_cost.py --check | ledger.json')
