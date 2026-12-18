"""Check Demo Git isolation and candidate provenance using disposable repositories."""
import os
from pathlib import Path
import subprocess
import tempfile
from unittest.mock import patch

from fixture import fixture_env, git_env
from release_check import snapshot


def commit(repo, env):
    def git(*args):
        subprocess.run(['git', '-c', 'core.hooksPath=/dev/null', *args], check=True,
                       cwd=repo, env=env, timeout=10)

    git('init', '-q')
    git('add', '.')
    git('-c', 'user.name=demo', '-c', 'user.email=demo@example.invalid',
        '-c', 'commit.gpgsign=false', 'commit', '-qm', 'fixture')


def main():
    if not __debug__:
        raise SystemExit('Do not disable checks')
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
        assert before == (outer/'.git/index').read_bytes()
        assert branch == subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=outer, env=git_env())
        print('PASS: caller Git index and HEAD intact, pinned tree excludes ignored files, '
              'nested packages included, dirty and unpacked sources are preflight only')


if __name__ == '__main__':
    main()
