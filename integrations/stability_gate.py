"""Check an isolated gateway or run a frozen hybrid or offline Demo series."""
import argparse
from contextlib import redirect_stdout
import hashlib
import json
import multiprocessing
import os
import platform
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time

from interval_demo import verify_routes
from fixture import add_source_options, provider_arguments, selected_sources, without_provider_keys
from release_check import digest, snapshot
import release_verify
import route_fixture
from test_model_chain import (GATEWAY_FAULTS, LIMIT_FAILURES, fault_passed, gateway_control,
                              gateway_results, limit_result, limit_results)

ROOT = Path(__file__).resolve().parent
WINDOWS = {"gateway": (), "hybrid": (0,) * 10, "offline": (120,) * 3 + (300,) * 3,
           "hybrid-once": (0,), "offline-once": (54,), "restart-once": (54,)}


def frozen(release):
    sums = release / 'SHA256SUMS'
    if sums.is_symlink() or not sums.is_file():
        raise ValueError('requires a complete release-check directory with SHA256SUMS')
    manifest = digest(sums)
    with tempfile.TemporaryDirectory() as tmp:
        source = snapshot(Path(tmp) / 'src', ROOT.parent)
    if source['preflight_only'] or not re.fullmatch('[0-9a-f]{40}', source['head']):
        raise ValueError('use a clean checkout at the release revision')
    info = release_verify.check_files(release, source, manifest)
    return dict(head=info['head'], host=info['host'], inputs_sha256=source['inputs_sha256'],
                checksums_sha256=manifest, mac=info['sha256']['swarmctl-darwin-arm64'],
                linux=info['sha256']['swarmctl-linux-amd64'],
                scripts={p.name: digest(p) for p in sorted(ROOT.glob('*.py'))})


def local_tools():
    return {k: subprocess.check_output([k, '--version'], env=without_provider_keys(), text=True, timeout=8).strip().splitlines()[0][:96]
            for k in ('codex', 'jcode', 'git')}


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


def gateway_files(summary):
    return {'control.json': summary['gateway']['control_sha256'], 'replay.json': summary['replay']['sha256'],
            'gateway.jsonl': summary['gateway']['sha256'], 'limits.jsonl': summary['limits']['sha256']}


def record_cases(out, summary, save, name, rows):
    summary['active'] = name + '.jsonl'
    section = summary[name]
    save()
    log = out / summary['active']
    cases = []
    checksum = hashlib.sha256()
    with log.open('xb') as stream:
        for row in rows:
            data = (json.dumps(row) + '\n').encode()
            stream.write(data)
            stream.flush()
            checksum.update(data)
            cases.append(row)
            section['completed'] = len(cases)
            save()
    section['sha256'] = checksum.hexdigest()
    return cases


def limit_failures(rows, version, seen):
    if tuple(row['fault'] for row in rows) != tuple(LIMIT_FAILURES):
        return ['limit coverage']
    failed = []
    for row in rows:
        code, rid = row['fault'], row['run']
        stopped, confirmed = limit_result(code, row)
        if not rid or rid in seen or row['gateway'] != version:
            failed.append(code + ': identity')
        elif not stopped or row.get('stopped_once') is not True:
            failed.append(code + ': stop')
        elif not confirmed or row.get('cause_confirmed') is not True:
            failed.append(code + ': cause')
        seen.add(rid)
    return failed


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
    if control.get('status') == 'BLOCKED':
        summary['gateway']['failed'] = ['control']
        raise RuntimeError('gateway control failed: ' + control['failure'])
    if (not control.get('run') or control.get('gateway') != 'native/6'
            or type(control.get('worker_overlap_ns')) is not int or control['worker_overlap_ns'] <= 0
            or control.get('entry') != 'CLI' or control.get('models') != 'synthetic' or control.get('status') != 'PASS'
            or not re.fullmatch('[0-9a-f]{64}', control.get('delivery_hash', ''))
            or [control.get(k) for k in ('runs', 'workers', 'integrations', 'turns', 'generation_requests', 'requests')] != [1, 2, 1, 4, 6, 6]):
        raise RuntimeError('gateway control failed')
    version = 'native/6'
    summary['active'] = 'replay.json'
    save()
    replay = route_fixture.replay(exe)
    path = out / summary['active']
    data = (json.dumps(replay, indent=2) + '\n').encode()
    with path.open('xb') as stream:
        stream.write(data)
    summary['replay'] = dict(passed=route_fixture.replay_passed(replay), completed=len(replay['offline_routing']),
                             failed=replay['failures'], sha256=hashlib.sha256(data).hexdigest())
    if not summary['replay']['passed']:
        summary['gateway']['failed'] = ['replay']
        raise RuntimeError('gateway replay failed: ' + ', '.join(replay['failures']))
    rows = record_cases(out, summary, save, 'gateway', gateway_results(exe))
    failed = gateway_failures(rows, version, control['run'])
    summary['gateway']['failed'] = failed
    summary['limits'] = dict(passed=False, completed=0)
    limits = record_cases(out, summary, save, 'limits', limit_results(exe))
    seen = {control['run'], *(row['run'] for row in rows)}
    limit_errors = limit_failures(limits, version, seen)
    summary['limits']['failed'] = limit_errors
    for name, expected in gateway_files(summary).items():
        if digest(out / name) != expected:
            raise RuntimeError(f'gateway report changed: {name}')
    if pin['local_tools'] != local_tools() or pin != dict(current(), local_tools=pin['local_tools']):
        raise RuntimeError('gateway tools or candidate changed during synthetic checks')
    summary['limits']['passed'] = not limit_errors
    if failed or limit_errors:
        summary['active'] = 'gateway.jsonl' if failed else 'limits.jsonl'
        raise RuntimeError('gateway checks failed: ' + ', '.join(failed + ['limit ' + e for e in limit_errors]))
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
    return dict(candidate=summary['candidate'], files={'summary.json': digest(out / 'summary.json'), **gateway_files(summary)})


def verify_local_gateway(exe, out, receipt, policy):
    if set(receipt['files']) != {'summary.json', 'control.json', 'replay.json', 'gateway.jsonl', 'limits.jsonl'}:
        raise RuntimeError('incomplete or unexpected gateway evidence')
    pin = receipt['candidate']
    if (policy.get('provider_version') != 'native/6' or policy.get('classifier') != 'swarm/task-v2'
            or local_tools() != pin['local_tools'] or digest(exe) != pin['binary_sha256']):
        raise RuntimeError('gateway tools or candidate changed after synthetic checks')
    for name, expected in receipt['files'].items():
        if digest(out / name) != expected:
            raise RuntimeError(f'gateway report changed: {name}')


def evaluate(record, window, pin, *, restart=False, studio=False):
    if window:
        assert record['offline_seconds'] == window and record['runtime']['sha256'] == pin['linux']
        assert all(record[k] is True for k in ('clock_stable',
            'workers_started_offline', 'verified', 'routes_verified',
            'duplicate_suppressed', 'checks_replayed', 'parallel', 'original_clean', 'cleanup'))
        if restart:
            from managed_live import assess_restart
            assert assess_restart(record) and record['delivered_offline'] is False
            assert record['restart']['attempt_ids'] == [a['id'] for a in record['attempts'][:3]]
        else:
            assert 'restart' not in record and record['first_reconnect_ready'] is True and record['delivered_offline'] is True
        assert record['first_session']['run'] == record['run'] == record['evidence']['run_id']
        assert record['first_session']['instance'] == record['runtime']['instance']
        assert record['cursor'] > record['first_session']['cursor']
        assert record['runtime']['key_sources'] == pin['key_sources']
        assert record['runtime']['policy'] == pin['routing']
        assert record['runtime']['tools'] == pin['tools']
        attempts, writes = record['attempts'], record['worker_write_calls']
        assert record['state'] == 'ready' and all(a['node'] == 'local' for a in attempts)
        run, report = record['run'], record['evidence']
        assert report['delivery_hash'] == record['delivery_hash']
    else:
        assert all(record[k] is True for k in ('passed', 'local_cleanup', 'remote_cleanup'))
        assert record['local_sha256'] == pin['mac'] and record['remote_sha256'] == pin['linux']
        assert record['key_sources'] == pin['key_sources']
        assert record['model_access'] == pin['model_access']
        assert record['policy'] == pin['policy'] and record['baseline_sha'] == pin['baseline']
        assert all(pin['tools'][k] == record['peer_tools'][k] for k in ('jcode', 'git'))
        assert pin['local_tools'] == record['local_tools']
        assert record['entry'] == ('studio-bridge' if studio else 'cli')
        assert record['receipts'] == 1 and record['remote_fixed_actions'] == 0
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
    assert report.get('schema') == 'swarm/6' and report['run_id'] == run and report['goal_id']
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


def sample_process(path, driver, argv, candidate, studio):
    with path.open('x') as stream, redirect_stdout(stream):
        if driver == 'managed':
            from managed_live import main as run
            run(argv, candidate=candidate)
        elif driver == 'dual':
            from dual_node import main as run
            run(argv, candidate=candidate, studio=studio)
        else:
            raise ValueError('unknown remote driver')


def sample(path, driver, argv, deadline, *, candidate=None, studio=None):
    proc = multiprocessing.get_context('spawn').Process(
        target=sample_process, args=(path, driver, argv, candidate, studio))
    proc.start()
    try:
        proc.join(deadline)
        if proc.exitcode is None:
            raise TimeoutError(path.name)
        if proc.exitcode:
            raise RuntimeError(f'{path.name} exited {proc.exitcode}')
    finally:
        if proc.is_alive():
            proc.terminate()
            proc.join(5)
            if proc.is_alive():
                proc.kill()
                proc.join()
        proc.close()
    raw = path.read_bytes()
    return json.loads(raw), hashlib.sha256(raw).hexdigest()


def main():
    p = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    p.add_argument('--execute', action='store_true', help='run billed hybrid or offline samples')
    p.add_argument('--series', choices=WINDOWS, required=True)
    p.add_argument('--candidate', type=Path, required=True)
    p.add_argument('--output', type=Path, required=True)
    p.add_argument('--checksums-sha256', help='gateway: trusted SHA-256 of the release checksum list')
    p.add_argument('--host')
    p.add_argument('--node-version')
    p.add_argument('--model-access', choices=('coordinator','direct'))
    p.add_argument('--studio-dir', type=Path, help='hybrid-once: run the Studio bridge instead of the CLI')
    p.add_argument('--offline-seconds', type=int, choices=(54, 120, 300), help='single offline or restart drill only')
    add_source_options(p)
    args = p.parse_args()
    args.key_sources = selected_sources(p, args)
    hybrid = args.series in ('hybrid','hybrid-once')
    if args.model_access and not hybrid:
        p.error('--model-access requires hybrid or hybrid-once')
    if not __debug__:
        p.error('requires assertions')
    if args.series == 'gateway':
        if args.key_sources:
            p.error('local synthetic checks do not use provider credentials')
        if args.execute or args.host is not None or args.node_version is not None:
            p.error('gateway is synthetic and local only; omit --execute, --host and --node-version')
    elif args.checksums_sha256 is not None:
        p.error('--checksums-sha256 is only for the synthetic gateway')
    elif not args.execute or not args.host or (not hybrid and not args.node_version):
        p.error('live series require --execute and --host; remote coordinators also require --node-version')
    elif not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,63}', args.host) or args.node_version is not None and not re.fullmatch(r'v\d+\.\d+\.\d+', args.node_version):
        p.error('expected one SSH alias and an explicit Node version')
    if args.studio_dir and (args.series != 'hybrid-once' or not (args.studio_dir / 'Package.swift').is_file()):
        p.error('--studio-dir requires hybrid-once and a Studio source directory')
    restart = args.series == 'restart-once'
    if args.offline_seconds and (args.series not in ('offline-once', 'restart-once') or (restart and args.offline_seconds == 300)):
        p.error('use --offline-seconds with offline-once or restart-once (restart: 54 or 120)')
    out = args.output.resolve()
    release = args.candidate.resolve(strict=True)
    if out.is_relative_to(release):
        p.error('keep the report outside the release directory')
    host = {('Darwin', 'arm64'): 'darwin-arm64', ('Linux', 'x86_64'): 'linux-amd64'}.get(
        (platform.system(), platform.machine()))
    if not host:
        p.error('requires a darwin-arm64 or linux-amd64 host')
    try:
        pin = frozen(release)
    except (ValueError, KeyError, OSError) as error:
        p.error(str(error))
    binary = release / ('swarmctl-' + host)
    checksum = args.checksums_sha256
    if checksum is None:
        if host != pin['host'] or not os.access(binary, os.X_OK):
            p.error('use a native executable release-check build or verify a gateway archive with --checksums-sha256')
        if args.series in ('hybrid', 'hybrid-once') and host != 'darwin-arm64':
            p.error('hybrid requires a native darwin-arm64 candidate')
        return run_series(args, out, release, pin, host, binary)
    if not re.fullmatch('[0-9a-f]{64}', checksum) or checksum != pin['checksums_sha256']:
        p.error('expected the trusted SHA-256 of SHA256SUMS for this release')
    with tempfile.TemporaryDirectory(prefix='swarm-gateway-') as tmp:
        exe = Path(tmp) / binary.name
        try:
            release_verify.verify(release, checksum, host, 'go', ROOT.parent)
            shutil.copyfile(binary, exe)
            if digest(exe) != pin['mac' if host == 'darwin-arm64' else 'linux']:
                p.error('native binary changed after verification')
            exe.chmod(0o700)
        except (ValueError, OSError, subprocess.CalledProcessError) as error:
            p.error(str(error))
        return run_series(args, out, release, pin, host, exe)


def run_series(args, out, release, pin, host, exe):
    hybrid = args.series in ('hybrid', 'hybrid-once')
    restart = args.series == 'restart-once'
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    windows = (args.offline_seconds,) if args.offline_seconds else WINDOWS[args.series]
    summary = dict(passed=False, series=args.series, host=args.host, gateway_host=host, candidate=pin, windows=windows,
                   request_limit=len(windows)*16, results=[])
    if windows:
        summary['entry'] = 'studio-bridge' if args.studio_dir else 'cli'
    def save():
        save_summary(out, summary)
    def check_inputs():
        if not all(pin[k] == v for k, v in frozen(release).items()) or pin['local_tools'] != local_tools():
            raise RuntimeError('candidate or tools changed')
        for name, expected in files.items():
            if digest(out / name) != expected:
                raise RuntimeError(f'changed evidence: {name}')
    save()
    seen = set()
    common = ['--host', args.host, '--release', pin['head'][:7], '--peer-sha256', pin['linux'], *provider_arguments(args.key_sources)]
    node = common + ['--node-version', args.node_version]
    if restart:
        node.append('--restart-at-approval')
    access = args.model_access or 'coordinator'
    mac = common + ['--bin', str(release / 'swarmctl-darwin-arm64'), '--git', '--models', '--model-access', access]
    try:
        check_gateway(exe, out, summary, save, lambda: frozen(release))
        if args.series == 'gateway':
            del summary['active']
            summary['passed'] = True
            print('Isolated gateway control and all fault checks passed')
            return
        files = gateway_files(summary)
        summary['files'] = files
        summary['active'] = 'fixed.json' if hybrid else 'preflight.json'
        save()
        check_inputs()
        if hybrid:
            fixed, files['fixed.json'] = sample(out / 'fixed.json', 'dual', mac, 220)
            if (not all(fixed[k] is True for k in ('passed', 'remote_cleanup', 'local_cleanup'))
                    or fixed['key_sources'] != args.key_sources or fixed['live'] is not False or fixed['policy'] != fixed['routing']['policy_fingerprint']
                    or fixed['model_access'] != access or fixed['local_tools'] != pin['local_tools']
                    or fixed['local_sha256'] != pin['mac'] or fixed['remote_sha256'] != pin['linux']):
                raise RuntimeError('fixed hybrid check did not match candidate or cleanup requirements')
            pin.update(baseline=fixed['baseline_sha'], key_sources=args.key_sources, model_access=access,
                       policy=fixed['policy'], routing=fixed['routing'], tools=fixed['peer_tools'])
        else:
            pre, files['preflight.json'] = sample(out / 'preflight.json', 'managed', node, 100)
            assert pre['cleanup'] and pre['generation_requests'] == 0 and pre['sha256'] == pin['linux']
            if pre['key_sources'] != args.key_sources:
                raise RuntimeError('remote provider source changed before submission')
            pin.update(key_sources=pre['key_sources'], policy=pre['policy']['policy_fingerprint'], routing=pre['policy'], tools=pre['tools'])
        assert pin['routing']['provider_version'] == 'native/6' and pin['routing']['classifier'] == 'swarm/task-v2'
        for i, window in enumerate(windows, 1):
            check_inputs()
            name = f'{i:02d}.json'
            summary['active'] = name
            save()
            start = time.monotonic()
            if window:
                data, checksum = sample(out / name, 'managed', node + ['--offline-seconds', str(window)], window+330, candidate=pin)
            else:
                data, checksum = sample(out / name, 'dual', mac, 410, candidate=pin, studio=args.studio_dir)
            rid, count = evaluate(data, window, pin, restart=restart, studio=bool(args.studio_dir))
            if not rid or rid in seen:
                raise ValueError('duplicate or missing Run')
            seen.add(rid)
            files[name] = checksum
            check_inputs()
            result = dict(file=name, run=rid, requests=count,
                          wall_seconds=round(time.monotonic()-start,3), sha256=checksum)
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
