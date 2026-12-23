import filecmp
from pathlib import Path
import subprocess
import tempfile
import unittest

from release_assets import ALIASES


ROOT = Path(__file__).resolve().parents[1]


class InstallTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='swarm-install-')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.bin = self.root/'local tools'
        self.command = ['make', 'install', f'BIN={self.bin}']

    def install(self, *args):
        return subprocess.run([*self.command, *args], cwd=ROOT, capture_output=True, text=True, timeout=120)

    def test_dangling_alias_is_occupied(self):
        self.bin.mkdir()
        link = self.bin/'swarm-mcp'
        link.symlink_to('absent')
        result = self.install()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(list(self.bin.iterdir()), [link])
        self.assertEqual(link.readlink(), Path('absent'))

    def test_refuse_redirected_directory(self):
        other = self.root/'existing'
        other.mkdir()
        self.bin.symlink_to(other, target_is_directory=True)
        self.assertNotEqual(self.install().returncode, 0)
        self.assertEqual(list(other.iterdir()), [])
        self.assertEqual(self.bin.readlink(), other)

    def test_failed_build_leaves_unrelated_files_alone(self):
        self.bin.mkdir()
        existing = self.bin/'other'
        existing.write_text('keep')
        self.assertNotEqual(self.install('GO=false').returncode, 0)
        self.assertEqual(list(self.bin.iterdir()), [existing])
        self.assertEqual(existing.read_text(), 'keep')

    def test_fresh_install_and_repeat(self):
        result = self.install()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual({p.name for p in self.bin.iterdir()}, {'swarmctl', *ALIASES})
        command = self.bin/'swarmctl'
        self.assertFalse(command.is_symlink())
        self.assertTrue(filecmp.cmp(ROOT/'bin/swarmctl', command, shallow=False))
        version = subprocess.check_output([ROOT/'bin/swarmctl', 'version'])
        for name in ('swarmctl', *ALIASES):
            if name != 'swarmctl':
                self.assertEqual((self.bin/name).readlink(), Path('swarmctl'))
            self.assertEqual(subprocess.check_output([self.bin/name, 'version']), version)
        before = {p.name: p.lstat() for p in self.bin.iterdir()}
        self.assertNotEqual(self.install().returncode, 0)
        self.assertEqual({p.name: p.lstat() for p in self.bin.iterdir()}, before)

    def test_competing_entry_during_build_is_preserved(self):
        builder = self.root/'builder'
        builder.write_text('#!/bin/sh\nset -eu\nwhile [ "$1" != -o ]; do shift; done\n'
                           'cp bin/swarmctl "$2"\necho other > "$SWARM_INSTALL_DIR/swarmd"\n')
        builder.chmod(0o700)
        result = self.install(f'GO={builder}')
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual([p.name for p in self.bin.iterdir()], ['swarmd'])
        self.assertEqual((self.bin/'swarmd').read_text(), 'other\n')


if __name__ == '__main__':
    unittest.main()
