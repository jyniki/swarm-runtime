"""Run the isolated CLI Demo with two fixed actions and export a replayable patch."""
import argparse
import hashlib
import json
from pathlib import Path

from fixture import binary
from studio_demo import TITLE, demo


def request(autonomy):
    return {
        'project': 'demo', 'commander': 'manual', 'goal': TITLE, 'source': 'cli',
        'policy': {'autonomy': autonomy},
        'tasks': [
            {'id': name, 'goal': name, 'action': name, 'write': [file]}
            for name, file in [('normalize', 'intervals.py'), ('serialize', 'serialize.py')]
        ],
    }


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
        evidence = cli('evidence', rid)
        digest = hashlib.sha256(patch).hexdigest()
        if (evidence['schema'] != 'swarm/4' or evidence['run_id'] != rid or evidence.get('calls')
                or not evidence['configured_checks_passed'] or evidence['base'] != row['request']['base']
                or evidence['delivery_hash'] != digest or row['goal']['delivery_hash'] != digest):
            raise RuntimeError('Demo evidence does not match delivery')
        for name, content in [('verify.py', (repo / 'verify.py').read_bytes()), ('delivery.patch', patch),
                              ('evidence.json', (json.dumps(evidence, indent=2) + '\n').encode())]:
            with (output / name).open('xb') as stream:
                stream.write(content)
        return dict(models='synthetic', run_id=rid, counts=counts, delivery_hash=digest, output=str(output))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--bin', default='bin/swarmctl')
    parser.add_argument('--output', required=True, type=Path, help='new directory for the patch, evidence and checks')
    args = parser.parse_args()
    executable = binary(args.bin)
    try:
        args.output.mkdir(mode=0o700)
    except OSError as error:
        parser.error(f'expected a new output directory: {error}')
    print(json.dumps(deliver(executable, args.output.resolve())))
