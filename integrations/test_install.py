import filecmp
import hashlib
import json
import sys
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import install
from release_assets import ALIASES


ROOT = Path(__file__).resolve().parents[1]


class InstallTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory(prefix='swarm-reference-')
        cls.addClassCleanup(tmp.cleanup)
        cls.reference = Path(tmp.name).resolve()/'swarmctl'
        subprocess.run(['make', 'build', f'SWARM_BUILD_DIR={cls.reference.parent}'], cwd=ROOT,
                       check=True, timeout=120, stdout=subprocess.DEVNULL)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='swarm-install-')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.bin = self.root/'local tools'
        self.command = ['make', 'install', f'BIN={self.bin}']

    def install(self, *args):
        return subprocess.run([*self.command, *args], cwd=ROOT, capture_output=True, text=True, timeout=120)

    def uninstall(self, target=None):
        return subprocess.run(['make', 'uninstall', f'BIN={target or self.bin}'], cwd=ROOT,
                              capture_output=True, text=True, timeout=15)

    def package(self):
        folder = self.root/'unpacked runtime'
        (folder/'bin').mkdir(parents=True)
        shutil.copyfile(ROOT/'integrations/install.py', folder/'install.py')
        shutil.copy2(self.reference, folder/'bin/swarmctl')
        target = {'Darwin': 'darwin-arm64', 'Linux': 'linux-amd64'}[os.uname().sysname]
        manifest = dict(platform=target, sha256=hashlib.sha256(self.reference.read_bytes()).hexdigest())
        (folder/'package.json').write_text(json.dumps(manifest))
        return folder

    def packaged(self, folder, *args):
        env = dict(PATH=str(self.root/'no tools'), HOME=str(self.root), BIN=str(self.bin))
        return subprocess.run([sys.executable, '-I', '-B', folder/'install.py', *args], env=env,
                              cwd=self.root, capture_output=True, text=True, timeout=12)

    def test_package_lifecycle_without_build_tools(self):
        folder = self.package()
        self.bin.mkdir()
        state = self.bin/'state'
        state.write_text('keep')
        for _ in range(2):
            result = self.packaged(folder, 'install', '--bin', self.bin)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertTrue(filecmp.cmp(self.bin/'swarmctl', self.reference, shallow=False))
            self.assertFalse((self.bin/'swarmctl').samefile(folder/'bin/swarmctl'))
            for alias in ALIASES:
                self.assertEqual((self.bin/alias).readlink(), Path('swarmctl'))
            self.assertNotEqual(self.packaged(folder, 'install', '--bin', self.bin).returncode, 0)
            self.assertNotEqual(self.packaged(folder, 'uninstall').returncode, 0)
            self.assertEqual(self.packaged(folder, 'uninstall', '--bin', self.bin).returncode, 0)
            self.assertEqual(list(self.bin.iterdir()), [state])
            self.assertEqual(state.read_text(), 'keep')

    def test_package_uninstall_requires_one_unambiguous_directory(self):
        folder = self.package()
        for args in [('--b', self.bin), ('--bin', self.root/'other', '--bin', self.bin),
                     ('--bin', self.bin, '--force'), ('--bin', '')]:
            with self.subTest(args=args):
                if not (self.bin/'swarmctl').exists():
                    self.assertEqual(self.packaged(folder, 'install', '--bin', self.bin).returncode, 0)
                result = self.packaged(folder, 'uninstall', *args)
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertTrue((self.bin/'swarmctl').is_file())

    def test_package_rejects_wrong_platform_replaced_binary_and_occupied_name(self):
        folder = self.package()
        manifest = folder/'package.json'
        original = manifest.read_bytes()
        manifest.write_text(json.dumps(dict(json.loads(original), platform='other')))
        result = self.packaged(folder, 'install', '--bin', self.bin)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('platform', result.stderr)
        manifest.write_bytes(original)
        binary = folder/'bin/swarmctl'
        binary.write_bytes(b'changed')
        self.assertNotEqual(self.packaged(folder, 'install', '--bin', self.bin).returncode, 0)
        binary.unlink()
        binary.symlink_to(self.reference)
        self.assertNotEqual(self.packaged(folder, 'install', '--bin', self.bin).returncode, 0)
        binary.unlink()
        shutil.copy2(self.reference, binary)
        self.bin.mkdir(exist_ok=True)
        (self.bin/'swarm').symlink_to('missing')
        self.assertNotEqual(self.packaged(folder, 'install', '--bin', self.bin).returncode, 0)
        self.assertEqual(list(self.bin.iterdir()), [self.bin/'swarm'])
        self.assertEqual((self.bin/'swarm').readlink(), Path('missing'))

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
        self.assertEqual({p.name for p in self.bin.iterdir()}, {'swarmctl', *ALIASES, '.swarm-install.json'})
        command = self.bin/'swarmctl'
        self.assertFalse(command.is_symlink())
        self.assertTrue(filecmp.cmp(self.reference, command, shallow=False))
        version = subprocess.check_output([self.reference, 'version'])
        for name in ('swarmctl', *ALIASES):
            if name != 'swarmctl':
                self.assertEqual((self.bin/name).readlink(), Path('swarmctl'))
            self.assertEqual(subprocess.check_output([self.bin/name, 'version']), version)
        before = {p.name: p.lstat() for p in self.bin.iterdir()}
        self.assertNotEqual(self.install().returncode, 0)
        self.assertEqual({p.name: p.lstat() for p in self.bin.iterdir()}, before)

    def test_uninstall_and_reinstall_preserve_neighbours_and_instance(self):
        self.bin.mkdir()
        other = self.bin/'other'
        other.write_text('keep')
        state = self.bin/'state'
        state.mkdir()
        (state/'config.json').write_text('keep')
        for _ in range(2):
            self.assertEqual(self.install().returncode, 0)
            result = self.uninstall()
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(set(self.bin.iterdir()), {other, state})
            self.assertEqual((state/'config.json').read_text(), 'keep')
            self.assertEqual(other.read_text(), 'keep')
            self.assertNotEqual(self.uninstall().returncode, 0)

    def test_uninstall_requires_explicit_directory_and_rejects_redirection(self):
        self.assertEqual(self.install().returncode, 0)
        redirect = self.root/'link'
        redirect.symlink_to(self.bin)
        self.assertNotEqual(self.uninstall(redirect).returncode, 0)
        env = dict(os.environ, BIN=str(self.bin))
        result = subprocess.run(['make', 'uninstall'], cwd=ROOT, env=env, capture_output=True, timeout=15)
        self.assertNotEqual(result.returncode, 0)
        result = subprocess.run(['make', 'uninstall', f'BIN={redirect}', f'SWARM_INSTALL_DIR={self.bin}'],
                                cwd=ROOT, capture_output=True, timeout=15)
        self.assertNotEqual(result.returncode, 0)
        self.assertTrue((self.bin/'swarmctl').is_file())

    def test_uninstall_refuses_copies_replacements_and_incomplete_installs(self):
        self.assertEqual(self.install().returncode, 0)
        copy = self.root/'copy'
        shutil.copytree(self.bin, copy, symlinks=True)
        self.assertNotEqual(self.uninstall(copy).returncode, 0)
        for name in ['.swarm-install.json', 'swarmctl', *ALIASES]:
            with self.subTest(name=name):
                path = self.bin/name
                saved = self.root/name
                path.rename(saved)
                self.assertNotEqual(self.uninstall().returncode, 0)
                if name in ALIASES:
                    path.symlink_to('swarmctl')
                elif name == 'swarmctl':
                    shutil.copy2(saved, path)
                else:
                    path.write_text('{}')
                before = {p.name: p.lstat().st_ino for p in self.bin.iterdir()}
                self.assertNotEqual(self.uninstall().returncode, 0)
                self.assertEqual({p.name: p.lstat().st_ino for p in self.bin.iterdir()}, before)
                saved.replace(path)
        with (self.bin/'swarmctl').open('ab') as stream:
            stream.write(b'changed')
        self.assertNotEqual(self.uninstall().returncode, 0)
        self.assertTrue((self.bin/'swarm').is_symlink())

    def test_uninstall_rechecks_files_after_moving(self):
        self.assertEqual(self.install().returncode, 0)
        rename = Path.rename

        def replace_during_removal(path, target):
            if path.name == 'swarmd':
                path.unlink()
                path.write_text('replacement')
            return rename(path, target)

        with patch.object(Path, 'rename', replace_during_removal), self.assertRaises(ValueError):
            install.uninstall(self.bin)
        self.assertEqual((self.bin/'swarmd').read_text(), 'replacement')
        self.assertTrue((self.bin/'swarmctl').is_file())
        self.assertTrue((self.bin/'swarm').is_symlink())
        self.assertFalse(list(self.bin.glob('.swarm-remove-*')))

    def test_uninstall_rollback_never_overwrites_competing_entry(self):
        self.assertEqual(self.install().returncode, 0)
        rename = Path.rename

        def compete(path, target):
            if path.name == 'swarmd':
                (self.bin/'swarm').write_text('other')
                raise OSError('interrupted')
            return rename(path, target)

        with patch.object(Path, 'rename', compete), self.assertRaisesRegex(RuntimeError, 'preserved files'):
            install.uninstall(self.bin)
        self.assertEqual((self.bin/'swarm').read_text(), 'other')
        recovery, = self.bin.glob('.swarm-remove-*')
        self.assertEqual((recovery/'swarm').readlink(), Path('swarmctl'))

    def test_competing_entry_during_build_is_preserved(self):
        builder = self.root/'builder'
        builder.write_text('#!/bin/sh\nset -eu\nwhile [ "$1" != -o ]; do shift; done\n'
                           'cp "$REFERENCE" "$2"\necho other > "$BIN/swarmd"\n')
        builder.chmod(0o700)
        result = self.install(f'GO={builder}', f'REFERENCE={self.reference}')
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual([p.name for p in self.bin.iterdir()], ['swarmd'])
        self.assertEqual((self.bin/'swarmd').read_text(), 'other\n')


if __name__ == '__main__':
    unittest.main()
