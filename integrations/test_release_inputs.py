"""Check Demo Git isolation and candidate provenance using disposable repositories."""
import io
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
from unittest.mock import patch
from urllib.parse import unquote, urlsplit

from fixture import fixture_env, git_env
from release_check import snapshot
from release_assets import ALIASES, DEMO, archive, unpack


def commit(repo, env):
    def git(*args):
        subprocess.run(['git', '-c', 'core.hooksPath=/dev/null', *args], check=True,
                       cwd=repo, env=env, timeout=10)

    git('init', '-q')
    git('add', '.')
    git('-c', 'user.name=demo', '-c', 'user.email=demo@example.invalid',
        '-c', 'commit.gpgsign=false', 'commit', '-qm', 'fixture')


def check_archives(root):
    assert 'LICENSE' in DEMO
    source = Path(__file__).resolve().parents[1]
    demo = {name: source/name for name in DEMO}
    archive(root/'demo.tar.gz', 'swarm-native-demo', demo)
    unpack(root/'demo.tar.gz', root/'demo', 'swarm-native-demo', demo)
    extracted = root/'demo/swarm-native-demo'
    for guide in extracted.rglob('*.md'):
        for target in re.findall(r'\]\(([^)]+)\)', guide.read_text(encoding='utf-8')):
            link = urlsplit(target)
            if link.scheme or link.netloc or not link.path:
                continue
            dest = (guide.parent/unquote(link.path)).resolve()
            assert dest.is_relative_to(extracted) and dest.is_file(), f'{guide.name}: missing packaged link {target}'
    files = {'bin/swarmctl': root/'outer/seed'}
    archive(root/'first.tar.gz', 'swarm-runtime', files, ALIASES)
    os.utime(root/'outer/seed', (1, 1))
    archive(root/'second.tar.gz', 'swarm-runtime', files, ALIASES)
    assert (root/'first.tar.gz').read_bytes() == (root/'second.tar.gz').read_bytes()
    unpack(root/'first.tar.gz', root/'unpack', 'swarm-runtime', files, ALIASES)
    bin_dir = root/'unpack/swarm-runtime/bin'
    assert (bin_dir/'swarm').readlink() == Path('swarmctl')
    assert (bin_dir/'swarm').read_text() == 'original'
    assert os.access(bin_dir/'swarmctl', os.X_OK)
    for name in DEMO:
        assert Path(name).suffix not in ('.json', '.db', '.token')
        assert not Path(name).name.startswith(('test_', 'lab.', 'benchmark', 'live.'))
    with tarfile.open(root/'first.tar.gz') as tar:
        assert all(member.uid == 0 and member.gid == 0 and member.mtime == 0 for member in tar)
    contaminated = {**files, 'api.token': root/'outer/seed'}
    archive(root/'extra.tar.gz', 'swarm-runtime', contaminated, ALIASES)
    try:
        unpack(root/'extra.tar.gz', root/'bad', 'swarm-runtime', files, ALIASES)
    except ValueError:
        assert not (root/'bad').exists()
    else:
        raise AssertionError('extra file accepted')
    with tarfile.open(root/'mode.tar.gz', 'w:gz') as tar:
        member = tarfile.TarInfo('swarm-runtime/bin/swarmctl')
        member.mode = 0o644
        member.size = 8
        tar.addfile(member, io.BytesIO(b'original'))
    try:
        unpack(root/'mode.tar.gz', root/'invalid-mode', 'swarm-runtime', files)
    except ValueError:
        assert not (root/'invalid-mode').exists()
    else:
        raise AssertionError('non-executable archive entry accepted')


def main():
    if not __debug__:
        raise SystemExit('Do not disable checks')
    required = ('deploy/swarm-node.py', 'cmd/swarmctl/main.go', 'pkg/protocol/protocol.go', 'integrations/multica/test_receipts.py',
                'integrations/test_native_routes.py', 'integrations/route_fixture.py')
    with tempfile.TemporaryDirectory(prefix='release-inputs-') as tmp:
        root = Path(tmp).resolve()
        outer = root/'outer'
        outer.mkdir()
        (outer/'seed').write_text('original')
        commit(outer, git_env())
        before = (outer/'.git/index').read_bytes()
        branch = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=outer, env=git_env())
        with patch.dict(os.environ, GIT_DIR=str(outer/'.git'), GIT_WORK_TREE=str(outer),
                        GIT_INDEX_FILE=str(outer/'.git/index')):
            for live in (False, True):
                # No model calls: only Git commands in both kinds of fixture.
                repo = root/('live' if live else 'offline')
                package = repo/'internal/one/two'
                package.mkdir(parents=True)
                (package/'value.go').write_text('committed')
                for name in required:
                    (repo/name).parent.mkdir(parents=True, exist_ok=True)
                    (repo/name).write_text(name)
                (repo/'.gitignore').write_text('extra.go\n')
                commit(repo, fixture_env(repo, repo/'state', 1, live=live))
                assert (repo/'.git').is_dir()
            (repo/'extra.go').write_text('ignored')
            info = snapshot(root/'clean', repo)
            assert not info['preflight_only'] and info['head'] != branch.decode().strip()
            assert (root/'clean/internal/one/two/value.go').read_text() == 'committed'
            assert not (root/'clean/extra.go').exists()
            (package/'value.go').write_text('uncommitted')
            assert snapshot(root/'dirty', repo)['preflight_only']
            assert (root/'dirty/internal/one/two/value.go').read_text() == 'uncommitted'
            # A source ZIP unpacked inside another Git checkout must not borrow its HEAD.
            unpacked = outer/'unpacked'
            (root/'clean').rename(unpacked)
            info = snapshot(root/'archive', unpacked)
            assert info['head'] is None and info['preflight_only']
            assert (root/'archive/internal/one/two/value.go').read_text() == 'committed'
            for candidate in (root/'dirty', root/'archive'):
                for name in required:
                    assert (candidate/name).read_text() == name
        assert before == (outer/'.git/index').read_bytes()
        assert branch == subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=outer, env=git_env())
        check_archives(root)
        print('PASS: caller Git index and HEAD intact, pinned tree excludes ignored files, '
              'nested packages included, preflight labels, deterministic archive and extra-file rejection')


if __name__ == '__main__':
    main()
