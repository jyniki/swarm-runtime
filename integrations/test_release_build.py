import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

from fixture import git_env
import release_check
import release_verify
from test_release_inputs import commit


class ReleaseBuildTests(unittest.TestCase):
    def test_unsupported_python_stops_before_creating_output(self):
        script = 'import sys, runpy; sys.version_info=(3,10,12); runpy.run_path(sys.argv.pop(1), run_name="__main__")'
        for name, args in [('install.py', ['install', '--bin']), ('release_check.py', [])]:
            with self.subTest(script=name):
                target = self.root/name
                result = subprocess.run([sys.executable, '-B', '-c', script, name, *args, target],
                                        cwd=Path(__file__).parent, env={'PATH': str(self.root/'no-tools')}, capture_output=True, text=True,
                                        timeout=10)
                self.assertIn('Python 3.11+', result.stderr)
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(target.exists())

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.repo = self.root/'git checkout'
        self.src = self.root/'clean archive'
        (self.repo/'cmd/swarmctl').mkdir(parents=True)
        shutil.copyfile(release_check.ROOT/'Makefile', self.repo/'Makefile')
        (self.repo/'go.mod').write_text('module example.invalid/demo\n\ngo 1.23\n')
        (self.repo/'cmd/swarmctl/main.go').write_text('package main\nfunc main() { println(1) }\n')
        commit(self.repo, git_env())
        self.assertFalse(release_check.snapshot(self.src, self.repo)['preflight_only'])
        self.go = os.environ.get('GO', 'go')

    def build(self, cwd, *targets):
        env = dict(git_env(live=True), GOPROXY='off', GOTOOLCHAIN='local', GOENV='off')
        subprocess.run(['make', *targets, 'GO='+self.go], cwd=cwd, env=env, check=True)
        return release_check.digest(cwd/'bin/swarmctl')

    def test_git_and_archive_produce_identical_native_command(self):
        self.assertEqual(self.build(self.repo, 'build'), self.build(self.src, 'build'))

    def test_import_check_works_without_studio_docs_and_rejects_direct_sql(self):
        script = self.src/'integrations/test_boundaries.py'
        script.parent.mkdir()
        shutil.copyfile(release_check.ROOT/'integrations/test_boundaries.py', script)
        command = [sys.executable, '-B', script, self.go]
        env = dict(git_env(live=True), GOPROXY='off', GOWORK='off', GOENV='off')
        subprocess.run(command, cwd=self.src, env=env, check=True)
        (self.src/'cmd/swarmctl/main.go').write_text('package main\nimport _ "database/sql"\nfunc main() {}\n')
        result = subprocess.run(command, cwd=self.src, env=env, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('directly imports database/sql', result.stderr)

    def test_rebuild_rejects_a_different_program_for_either_target(self):
        self.build(self.repo, 'build', 'linux', 'darwin')
        hashes = {f'swarmctl-{t}': release_check.digest(self.repo/f'bin/swarmctl-{t}')
                  for t in release_check.TARGETS}
        release_verify.verify_rebuild(self.src, hashes, self.go)
        (self.repo/'cmd/swarmctl/main.go').write_text('package main\nfunc main() { println(2) }\n')
        self.build(self.repo, 'build', 'linux', 'darwin')
        for name in hashes:
            changed = release_check.digest(self.repo/'bin'/name)
            with self.subTest(name=name), self.assertRaisesRegex(ValueError, name):
                release_verify.verify_rebuild(self.src, {**hashes, name: changed}, self.go)


if __name__ == '__main__':
    unittest.main()
