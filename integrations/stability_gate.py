"""Check an isolated gateway or run a frozen hybrid or offline Demo series."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import time

from interval_demo import verify_routes
from test_model_chain import GATEWAY_FAULTS, fault_passed, gateway_control, gateway_results

ROOT = Path(__file__).resolve().parent
WINDOWS = {"gateway": (), "hybrid": (0,) * 10, "offline": (120,) * 3 + (300,) * 3}


def digest(file):
    return hashlib.sha256(file.read_bytes()).hexdigest()


def frozen(release):
    info = json.loads((release / 'local-check.json').read_text())
    revision = info['head']
    if (info['preflight_only'] is not False or info['host'] not in ('darwin-arm64', 'linux-amd64')
            or not re.fullmatch('[0-9a-f]{40}', revision)):
        raise ValueError('requires a pinned release-check candidate')
    for name in ['swarmctl-darwin-arm64', 'swarmctl-linux-amd64']:
        if digest(release / name) != info['sha256'][name]:
            raise ValueError('candidate binary changed')
    def git(*args):
        return subprocess.check_output(['git', '-C', ROOT.parent, *args], text=True).strip()
    if git('rev-parse', 'HEAD') != revision or git('status', '--porcelain', '--untracked-files=all'):
        raise ValueError('use a clean checkout at the release revision')
    return dict(head=revision, host=info['host'], mac=info['sha256']['swarmctl-darwin-arm64'],
                linux=info['sha256']['swarmctl-linux-amd64'],
                scripts={p.name: digest(p) for p in sorted(ROOT.glob('*.py'))})


def local_tools():
    return {k: subprocess.check_output([k, '--version'], text=True, timeout=8).strip().splitlines()[0][:96]
            for k in ('codex', 'jcode', 'magpie', 'git')}


def gateway_failures(rows, version, control_id):
    if tuple(row['fault'] for row in rows) != GATEWAY_FAULTS:
        return ['fault coverage']
    seen, failed = {control_id}, []
    for row in rows:
        rid = row['run']
        if (not rid or rid in seen or row['models'] != 'synthetic' or row['gateway'] != version
                or not fault_passed(row['fault'], row)):
            failed.append(row['fault'])
        seen.add(rid)
    return failed


def save_summary(out, summary):
    tmp = out / 'summary.part'
    tmp.write_text(json.dumps(summary, indent=2) + '\n')
    tmp.replace(out / 'summary.json')


def check_gateway(exe, out, summary, save, current):
    pin = summary['candidate']
    summary['active'] = 'control.json'
    summary['gateway'] = dict(passed=False, completed=0)
    save()
    pin['local_tools'] = local_tools()
    control = gateway_control(exe)
    baseline = out / summary['active']
    with baseline.open('x') as stream:
        print(json.dumps(control, indent=2), file=stream)
    summary['gateway']['control_sha256'] = digest(baseline)
    if (not control.get('run') or control.get('gateway') != pin['local_tools']['magpie']
            or control.get('entry') != 'CLI' or control.get('models') != 'synthetic' or control.get('status') != 'PASS'
            or not re.fullmatch('[0-9a-f]{64}', control.get('delivery_hash', ''))
            or [control.get(k) for k in ('runs', 'workers', 'integrations', 'turns', 'generation_requests')] != [1, 2, 1, 4, 6]):
        raise RuntimeError('gateway control failed')
    summary['active'] = 'gateway.jsonl'
    save()
    rows = []
    log = out / summary['active']
    with log.open('x') as stream:
        for row in gateway_results(exe):
            print(json.dumps(row), file=stream, flush=True)
            rows.append(row)
            summary['gateway']['completed'] = len(rows)
            save()
    failed = gateway_failures(rows, pin['local_tools']['magpie'], control['run'])
    summary['gateway'].update(failed=failed, sha256=digest(log))
    if failed:
        raise RuntimeError('gateway checks failed: ' + ', '.join(failed))
    if pin['local_tools'] != local_tools() or pin != dict(current(), local_tools=pin['local_tools']):
        raise RuntimeError('gateway tools or candidate changed during synthetic checks')
    summary['gateway']['passed'] = True


def local_gateway(exe, out, entry):
    if not __debug__:
        raise RuntimeError('gateway checks require assertions')
    out.mkdir(mode=0o700)

    def current():
        return dict(binary_sha256=digest(exe))

    summary = dict(entry=entry, candidate=current(), models='synthetic', passed=False)
    try:
        check_gateway(exe, out, summary, lambda: save_summary(out, summary), current)
        del summary['active']
        summary['passed'] = True
    except BaseException as error:
        summary['stopped'] = type(error).__name__
        raise
    finally:
        save_summary(out, summary)
    return dict(candidate=summary['candidate'], files={
        'summary.json': digest(out / 'summary.json'),
        'control.json': summary['gateway']['control_sha256'],
        'gateway.jsonl': summary['gateway']['sha256'],
    })


def verify_local_gateway(exe, out, receipt, policy):
    pin = receipt['candidate']
    if (policy.get('magpie_cli_version') != pin['local_tools']['magpie']
            or local_tools() != pin['local_tools'] or digest(exe) != pin['binary_sha256']):
        raise RuntimeError('gateway tools or candidate changed after synthetic checks')
    for name, expected in receipt['files'].items():
        if digest(out / name) != expected:
            raise RuntimeError(f'gateway report changed: {name}')


def evaluate(record, window, pin):
    if window:
        assert record['offline_seconds'] == window and record['runtime']['sha256'] == pin['linux']
        assert all(record[k] is True for k in ('clock_stable', 'first_reconnect_ready',
            'workers_started_offline', 'delivered_offline', 'verified', 'routes_verified',
            'duplicate_suppressed', 'checks_replayed', 'parallel', 'original_clean', 'cleanup'))
        assert record['first_session']['run'] == record['run'] == record['evidence']['run_id']
        assert record['first_session']['instance'] == record['runtime']['instance']
        assert record['cursor'] > record['first_session']['cursor']
        assert record['runtime']['policy'] == pin['routing']
        assert record['runtime']['tools'] == pin['tools']
        attempts, writes = record['attempts'], record['worker_write_calls']
        assert record['state'] == 'ready' and all(a['node'] == 'local' for a in attempts)
        run, report = record['run'], record['evidence']
        assert report['delivery_hash'] == record['delivery_hash']
    else:
        assert all(record[k] is True for k in ('passed', 'local_cleanup', 'remote_cleanup'))
        assert record['local_sha256'] == pin['mac'] and record['remote_sha256'] == pin['linux']
        assert record['policy'] == pin['policy'] and record['baseline_sha'] == pin['baseline']
        assert all(pin['tools'][k] == record['peer_tools'][k] for k in ('jcode', 'magpie', 'git'))
        assert pin['local_tools'] == record['local_tools']
        assert record['entry'] == 'cli' and record['receipts'] == 1 and record['remote_fixed_actions'] == 0
        live = record['delivery']['live']
        assert live['workers'] == 2 and live['integrations'] == 1 and sorted(live['nodes']) == ['local','peer']
        assert all(live[k] is True for k in ('parallel', 'ref_removed', 'original_clean', 'checks_replayed'))
        attempts = live['attempts']
        writes = [a.get('jcode_write_calls') for a in attempts if a['kind'] == 'worker']
        assert [a['node'] for a in attempts if a['kind'] == 'worker'] == live['nodes']
        assert all(a['node'] == 'local' for a in attempts if a['kind'] != 'worker')
        run, report = live['run'], live['evidence']
        assert report['base'] == pin['baseline'] and report['delivery_hash'] == live['delivery_sha256']
    assert [a['kind'] for a in attempts] == ['plan', 'worker', 'worker', 'integration', 'review']
    assert len({a['id'] for a in attempts}) == 5 and all(a['id'] and a['status'] == 'done' for a in attempts)
    assert len(writes) == 2 and all(type(n) is int and n == 1 for n in writes), 'unverified worker writes'
    assert report.get('schema') == 'swarm/4' and report['run_id'] == run and report['goal_id']
    assert report['state'] == 'ready' and report['configured_checks_passed'] is True
    assert report['revision'] == report['goal_revision'] == 1
    assert re.fullmatch('[a-f0-9]{64}', report['delivery_hash'])
    calls = report['calls']
    assert 4 <= len(calls) <= 16
    sequence = {}
    for c in calls:
        index = c['attempt_index']
        assert type(index) is int and type(c['request_index']) is int
        sequence[index] = sequence.get(index, 0) + 1
        assert c['request_index'] == sequence[index], 'missing or duplicate generation receipt'
    verify_routes(attempts, calls, pin['routing'])
    return run, len(calls)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--execute', action='store_true', help='run billed hybrid or offline samples')
    p.add_argument('--series', choices=WINDOWS, required=True)
    p.add_argument('--candidate', type=Path, required=True)
    p.add_argument('--output', type=Path, required=True)
    p.add_argument('--host')
    p.add_argument('--node-version')
    args = p.parse_args()
    if not __debug__:
        p.error('requires assertions')
    if args.series == 'gateway':
        if args.execute or args.host is not None or args.node_version is not None:
            p.error('gateway is synthetic and local only; omit --execute, --host and --node-version')
    elif not args.execute or not args.host or not args.node_version:
        p.error('live series require --execute, --host and --node-version')
    out = args.output.resolve()
    release = args.candidate.resolve(strict=True)
    pin = frozen(release)
    if args.series == 'hybrid' and pin['host'] != 'darwin-arm64':
        p.error('hybrid requires a native darwin-arm64 candidate')
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    windows = WINDOWS[args.series]
    summary = dict(passed=False, series=args.series, host=args.host, candidate=pin, windows=windows,
                   request_limit=len(windows)*16, results=[])
    def save():
        save_summary(out, summary)
    def run(name, script, flags, deadline):
        cmd = [sys.executable, '-B', str(ROOT / script), '--host', args.host,
               '--release', pin['head'][:7], '--peer-sha256', pin['linux'], *flags]
        with (out / name).open('x') as log:
            proc = subprocess.run(cmd, stdout=log, stderr=subprocess.PIPE, timeout=deadline)
        if proc.returncode != 0:
            raise RuntimeError(f'{name} exited {proc.returncode}')
        return json.loads((out / name).read_text())
    save()
    seen = set()
    node = ['--node-version', args.node_version]
    mac = ['--bin', str(release / 'swarmctl-darwin-arm64'), '--git', '--models']
    try:
        check_gateway(release / ('swarmctl-' + pin['host']), out, summary, save, lambda: frozen(release))
        if args.series == 'gateway':
            del summary['active']
            summary['passed'] = True
            print('Isolated gateway control and all fault checks passed')
            return
        summary['active'] = 'preflight.json'
        save()
        pre = run('preflight.json', 'managed_live.py', node, 100)
        assert pre['cleanup'] and pre['generation_requests'] == 0 and pre['sha256'] == pin['linux']
        pin.update(policy=pre['policy']['policy_fingerprint'], routing=pre['policy'], tools=pre['tools'])
        assert pin['tools']['magpie'] == pin['routing']['magpie_cli_version'] == pin['local_tools']['magpie']
        if args.series == 'hybrid':
            summary['active'] = 'fixed.json'
            save()
            fixed = run('fixed.json', 'dual_node.py', mac, 220)
            assert fixed['passed'] and fixed['policy'] == pin['policy'] and fixed['remote_cleanup']
            pin['baseline'] = fixed['baseline_sha']
        for i, window in enumerate(windows, 1):
            assert all(pin[k] == v for k,v in frozen(release).items())
            assert pin['local_tools'] == local_tools()
            name = f'{i:02d}.json'
            summary['active'] = name
            save()
            start = time.monotonic()
            if window:
                data = run(name, 'managed_live.py', node + ['--offline-seconds', str(window), '--execute'], window+330)
            else:
                data = run(name, 'dual_node.py', mac + ['--live', '--normal-only'], 410)
            rid, count = evaluate(data, window, pin)
            if not rid or rid in seen:
                raise ValueError('duplicate or missing Run')
            seen.add(rid)
            result = dict(file=name, run=rid, requests=count,
                          wall_seconds=round(time.monotonic()-start,3), sha256=digest(out / name))
            summary['results'].append(result)
            del summary['active']
            save()
            print(name, rid, 'verified', count, flush=True)
        summary['passed'] = len(seen) == len(windows)
    except BaseException as e:
        summary['stopped'] = type(e).__name__
        raise
    finally:
        save()


if __name__ == '__main__':
    main()
