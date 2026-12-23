"""Run the isolated CLI Demo with two fixed actions and export a replayable patch."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile

from fixture import binary, git_env
from studio_demo import PROGRAMS, TITLE, VERIFY, demo


def request(autonomy):
    return {
        'project': 'demo', 'commander': 'manual', 'goal': TITLE, 'source': 'cli',
        'policy': {'autonomy': autonomy},
        'tasks': [
            {'id': name, 'goal': name, 'action': name, 'write': [file]}
            for name, file in [('normalize', 'intervals.py'), ('serialize', 'serialize.py')]
        ],
    }


def unique_fields(pairs):
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError('Duplicate evidence field')
    return fields


def check_evidence(evidence, patch):
    if not isinstance(evidence, dict):
        raise ValueError('Expected a Demo evidence object')
    expected = dict(schema='swarm/4', state='ready', configured_checks_passed=True, calls=[],
                    goal_revision=1, revision=1, delivery_hash=hashlib.sha256(patch).hexdigest())
    for name, pattern in [('run_id', r'[0-9a-f]{24}'), ('goal_id', r'[0-9a-f]{24}'),
                          ('base', r'[0-9a-f]{40}(?:[0-9a-f]{24})?')]:
        value = evidence.get(name)
        if not isinstance(value, str) or not re.fullmatch(pattern, value):
            raise ValueError(f'Invalid Demo {name}')
        expected[name] = value
    if evidence != expected or any(type(evidence[k]) is not type(v) for k, v in expected.items()):
        raise ValueError('Expected swarm/4 synthetic delivery evidence matching delivery.patch')


def verify(output):
    patch = (output / 'delivery.patch').read_bytes()
    evidence = json.loads((output / 'evidence.json').read_text(encoding='utf-8'), object_pairs_hook=unique_fields)
    check_evidence(evidence, patch)
    if (output / 'verify.py').read_bytes() != VERIFY.encode():
        raise ValueError('Demo checks differ from this build')
    with tempfile.TemporaryDirectory(prefix='swarm-replay-') as tmp:
        root = Path(tmp).resolve()
        env = dict(git_env(), HOME=str(root))

        def run(*args, data=None):
            return subprocess.run(args, input=data, cwd=root, env=env, check=True,
                                  capture_output=True, timeout=10).stdout

        run('git', 'init', '-q')
        run('git', 'apply', '--cached', '-', data=patch)
        if run('git', 'ls-files', '-z').split(b'\0') != [name.encode() for name in sorted(PROGRAMS)] + [b'']:
            raise ValueError('Unexpected Demo files')
        for name, program in PROGRAMS.items():
            content = run('git', 'show', ':' + name)
            if content != program.encode() or not run('git', 'ls-files', '-s', '--', name).startswith(b'100644 '):
                raise ValueError(f'Unexpected Demo file: {name}')
            (root / name).write_bytes(content)
        (root / 'verify.py').write_bytes(VERIFY.encode())
        if run(sys.executable, '-B', '-S', 'verify.py').strip() != b'3 checks passed':
            raise ValueError('Demo checks failed')
        print('3 checks passed')


def deliver(exe, output):
    with demo(exe) as (state, repo, run):
        def cli(*args):
            return json.loads(run(exe, *args).stdout)

        file = state / 'request.json'
        file.write_text(json.dumps(request('L3')))
        rid = cli('submit', file, '--key', 'quickstart')['id']
        row = cli('wait', rid, '20')
        if row['state'] != 'ready' or not row['goal']['verified'] or row['goal']['accepted']:
            raise RuntimeError(f"Demo not delivered: {row['state']}")
        workers = [a for a in row['attempts'] if a['kind'] == 'worker' and a['status'] == 'done']
        counts = [len(cli('list')), len(workers), sum(a['kind'] == 'integration' for a in row['attempts'])]
        if counts != [1, 2, 1] or max(a['started'] for a in workers) >= min(a['ended'] for a in workers):
            raise RuntimeError('Expected two parallel workers and one integration')
        work = Path(row['delivery']).resolve(strict=True)
        if not work.is_relative_to(state.parent / 'trees') or run('git', 'status', '--porcelain').stdout:
            raise RuntimeError('Unexpected workspace or source changes')
        patch = run('git', '-C', work, 'diff', '--no-ext-diff', '--no-textconv', '--no-renames',
                    '--cached', '--binary', '--full-index', row['request']['base'], '--').stdout.encode()
        evidence = json.loads(run(exe, 'evidence', rid).stdout, object_pairs_hook=unique_fields)
        check_evidence(evidence, patch)
        digest = evidence['delivery_hash']
        if (evidence['run_id'] != rid or evidence['goal_id'] != row['goal']['id']
                or evidence['goal_revision'] != row['goal']['revision'] or evidence['revision'] != row['revision']
                or evidence['base'] != row['request']['base'] or row['goal']['delivery_hash'] != digest):
            raise RuntimeError('Demo evidence does not match delivery')
        for name, content in [('verify.py', (repo / 'verify.py').read_bytes()), ('delivery.patch', patch),
                              ('evidence.json', (json.dumps(evidence, indent=2) + '\n').encode())]:
            with (output / name).open('xb') as stream:
                stream.write(content)
        return dict(models='synthetic', run_id=rid, counts=counts, delivery_hash=digest, output=str(output))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--bin', help='Runtime executable for --output (default: bin/swarmctl)')
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--output', type=Path, help='new directory for the patch, evidence and checks')
    mode.add_argument('--verify', type=Path, help='replay an exported Demo without starting a Runtime')
    args = parser.parse_args()
    if args.verify is not None:
        if args.bin is not None:
            parser.error('--bin only applies to --output')
        try:
            verify(args.verify)
        except (OSError, ValueError, subprocess.SubprocessError) as error:
            parser.error(f'Demo replay failed: {error}')
        sys.exit(0)
    executable = binary(args.bin or 'bin/swarmctl')
    try:
        args.output.mkdir(mode=0o700)
    except OSError as error:
        parser.error(f'expected a new output directory: {error}')
    print(json.dumps(deliver(executable, args.output.resolve())))
