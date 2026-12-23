"""Run a frozen hybrid or offline Demo series. No automatic retries or upgrades."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parent
WINDOWS = {"hybrid": (0,) * 10, "offline": (120,) * 3 + (300,) * 3}


def digest(file):
    return hashlib.sha256(file.read_bytes()).hexdigest()


def frozen(release):
    info = json.loads((release / 'local-check.json').read_text())
    revision = info['head']
    if info['preflight_only'] or not re.fullmatch('[0-9a-f]{40}', revision):
        raise ValueError('requires a pinned release-check candidate')
    for name in ['swarmctl-darwin-arm64', 'swarmctl-linux-amd64']:
        if digest(release / name) != info['sha256'][name]:
            raise ValueError('candidate binary changed')
    def git(*args):
        return subprocess.check_output(['git', '-C', ROOT.parent, *args], text=True).strip()
    if git('rev-parse', 'HEAD') != revision or git('status', '--porcelain', '--untracked-files=all'):
        raise ValueError('use a clean checkout at the release revision')
    return dict(head=revision, mac=info['sha256']['swarmctl-darwin-arm64'],
                linux=info['sha256']['swarmctl-linux-amd64'],
                scripts={p.name: digest(p) for p in sorted(ROOT.glob('*.py'))})


def evaluate(record, window, pin):
    if window:
        assert record['offline_seconds'] == window and record['runtime']['sha256'] == pin['linux']
        assert all(record[k] is True for k in ('clock_stable', 'first_reconnect_ready',
            'workers_started_offline', 'delivered_offline', 'verified', 'routes_verified',
            'duplicate_suppressed', 'checks_replayed', 'parallel', 'original_clean', 'cleanup'))
        assert record['first_session']['run'] == record['run'] == record['evidence']['run_id']
        assert record['first_session']['instance'] == record['runtime']['instance']
        assert record['cursor'] > record['first_session']['cursor']
        assert record['runtime']['policy']['policy_fingerprint'] == pin['policy']
        assert record['runtime']['tools'] == pin['tools']
        run, report = record['run'], record['evidence']
        assert report['delivery_hash'] == record['delivery_hash']
    else:
        assert record['passed'] and record['local_cleanup'] and record['remote_cleanup']
        assert record['local_sha256'] == pin['mac'] and record['remote_sha256'] == pin['linux']
        assert record['policy'] == pin['policy'] and record['baseline_sha'] == pin['baseline']
        assert all(pin['tools'][k] == record['peer_tools'][k] for k in ('jcode', 'magpie', 'git'))
        assert pin['local_tools'] == record['local_tools']
        assert record['entry'] == 'cli' and record['receipts'] == 1 and record['remote_fixed_actions'] == 0
        live = record['delivery']['live']
        assert live['workers'] == 2 and live['integrations'] == 1 and sorted(live['nodes']) == ['local','peer']
        assert live['parallel'] and live['ref_removed'] and live['original_clean'] and live['checks_replayed']
        run, report = live['run'], live['evidence']
        assert report['base'] == pin['baseline'] and report['delivery_hash'] == live['delivery_sha256']
    assert report.get('schema') == 'swarm/4' and report['run_id'] == run and report['goal_id']
    assert report['state'] == 'ready' and report['configured_checks_passed'] is True
    assert report['revision'] == report['goal_revision'] == 1
    assert re.fullmatch('[a-f0-9]{64}', report['delivery_hash'])
    calls = report['calls']
    assert all(c.get('http_status') == 200 and not c.get('failure') for c in calls)
    assert 4 <= len(calls) <= 16 and {c['attempt_index'] for c in calls} == {1,2,3,5}
    return run, len(calls)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--execute', action='store_true', required=True, help='run billed model samples')
    p.add_argument('--series', choices=WINDOWS, required=True)
    p.add_argument('--candidate', type=Path, required=True)
    p.add_argument('--output', type=Path, required=True)
    p.add_argument('--host', required=True)
    p.add_argument('--node-version', required=True)
    args = p.parse_args()
    if not __debug__:
        p.error('requires assertions')
    out = args.output.resolve()
    release = args.candidate.resolve(strict=True)
    pin = frozen(release)
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    windows = WINDOWS[args.series]
    summary = dict(passed=False, series=args.series, host=args.host, candidate=pin, windows=windows,
                   request_limit=len(windows)*16, results=[])
    def save():
        tmp = out / 'summary.part'
        tmp.write_text(json.dumps(summary, indent=2) + '\n')
        tmp.replace(out / 'summary.json')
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
        pre = run('preflight.json', 'managed_live.py', node, 100)
        assert pre['cleanup'] and pre['generation_requests'] == 0 and pre['sha256'] == pin['linux']
        pin.update(policy=pre['policy']['policy_fingerprint'], tools=pre['tools'])
        if args.series == 'hybrid':
            fixed = run('fixed.json', 'dual_node.py', mac, 220)
            assert fixed['passed'] and fixed['policy'] == pin['policy'] and fixed['remote_cleanup']
            pin['baseline'] = fixed['baseline_sha']
            pin['local_tools'] = {k: subprocess.check_output([k, '--version'], text=True, timeout=8)
                                  .strip().splitlines()[0][:96] for k in ('codex', 'jcode', 'magpie', 'git')}
        for i, window in enumerate(windows, 1):
            assert all(pin[k] == v for k,v in frozen(release).items())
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
