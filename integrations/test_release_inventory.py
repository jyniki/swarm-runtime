import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
import stability_gate
from fixture import git_env
from release_check import digest, snapshot
from release_inventory import inventory, release_tag
from release_verify import check_files, check_inventories
from release_notices import render_notices
from release_assets import archive, unpack


class NoticeTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name) / 'module cache'
        self.root.mkdir()
        self.build = dict(GoVersion='go1.26.12', Deps=[dict(Path='example.org/lib', Version='v1.2.3', Sum='h1:abc')])
        self.modules = {'example.org/lib': ('v1.2.3', 'h1:abc', self.root)}
        self.go = self.root.parent / 'go'
        self.go.mkdir()
        (self.go/'LICENSE').write_text('Go license')
        (self.go/'PATENTS').write_text('Go grants')
        (self.root/'LICENSE').write_text('Copyright Demo')
        (self.root/'NOTICE').write_text('Preserve this notice')
        (self.root/'testdata').mkdir()
        (self.root/'testdata/LICENSE').write_text('Not linked')

    def render(self):
        return render_notices(self.build, self.go, self.modules, set())

    def test_only_linked_notices_without_local_paths(self):
        text = self.render().decode()
        for part in ['go1.26.12', 'Go license', 'Go grants', 'example.org/lib@v1.2.3',
                     'Copyright Demo', 'Preserve this notice']:
            self.assertIn(part, text)
        self.assertNotIn(str(self.root), text)
        self.assertNotIn('Not linked', text)

    def test_reject_unverified_notice_inputs(self):
        for modules in [{}, {'example.org/lib': ('v1.2.4', 'h1:abc', self.root)},
                        {'example.org/lib': ('v1.2.3', 'h1:other', self.root)}]:
            with self.assertRaises(ValueError):
                render_notices(self.build, self.go, modules, set())
        license = self.root/'LICENSE'
        license.unlink()
        with self.assertRaises(ValueError):
            self.render()
        license.symlink_to(self.go/'LICENSE')
        with self.assertRaises(ValueError):
            self.render()
        license.unlink()
        license.touch()
        with self.assertRaises(ValueError):
            self.render()

    def test_platform_notices_are_checked_before_extraction(self):
        vendor = 'vendor/example.org/component'
        library = self.go/'src'/vendor
        library.mkdir(parents=True)
        (library/'LICENSE').write_text('Target-specific terms')
        notice = self.root.parent/'THIRD_PARTY_NOTICES.txt'
        notice.write_bytes(render_notices(self.build, self.go, self.modules, {vendor}))
        self.assertIn('Target-specific terms', notice.read_text())
        files = {notice.name: notice}
        bundle, dest = self.root.parent/'tool.tar.gz', self.root.parent/'unpacked'
        archive(bundle, 'swarm-runtime', files)
        notice.write_bytes(self.render())
        with self.assertRaisesRegex(ValueError, 'THIRD_PARTY_NOTICES'):
            unpack(bundle, dest, 'swarm-runtime', files)
        self.assertFalse(dest.exists())


class DownloadedAssetsTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        self.source = dict(head='d'*40, inputs_sha256='a'*64, preflight_only=False)
        self.info = dict(self.source, version='4.0.0-alpha.1', host='linux-amd64',
                         unpacked_smoke_host='linux-amd64', cross_compiled_only=['darwin-arm64'])
        for name in ('swarmctl-darwin-arm64', 'swarmctl-linux-amd64', 'swarmctl-darwin-arm64.cdx.json',
                     'swarmctl-linux-amd64.cdx.json', 'swarm-runtime-linux-amd64.tar.gz',
                     'swarm-runtime-darwin-arm64.tar.gz', 'swarm-native-demo.tar.gz'):
            (self.root/name).write_text(name)
        self.info['sha256'] = {f.name: digest(f) for f in self.root.iterdir()}
        self.pin = self.seal()

    def seal(self):
        report = self.root/'local-check.json'
        report.write_text(json.dumps(self.info))
        sums = self.root/'SHA256SUMS'
        values = {**self.info['sha256'], report.name: digest(report)}
        sums.write_text(''.join(f'{value}  {key}\n' for key, value in values.items()))
        return digest(sums)

    def test_reject_swapped_or_unlisted_assets(self):
        self.assertEqual(check_files(self.root, self.source, self.pin), self.info)
        extra = self.root/'unlisted'
        extra.touch()
        with self.assertRaises(ValueError):
            check_files(self.root, self.source, self.pin)
        extra.unlink()
        binary = self.root/'swarmctl-darwin-arm64'
        binary.write_text('changed')
        with self.assertRaises(ValueError):
            check_files(self.root, self.source, self.pin)
        self.info['sha256'][binary.name] = digest(binary)
        self.seal()
        with self.assertRaises(ValueError):
            check_files(self.root, self.source, self.pin)

    def test_stability_gate_requires_complete_native_release_before_dispatch(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = Path(tmp)/'repo'
            scripts = repo/'integrations'
            scripts.mkdir(parents=True)
            (scripts/'demo.py').write_text('pass\n')
            for args in [('init', '-q'), ('add', 'integrations'),
                         ('-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid', 'commit', '-qm', 'fixture')]:
                subprocess.run(['git', '-C', repo, '-c', 'core.hooksPath=/dev/null', *args],
                               env=git_env(), timeout=10, check=True)
            source = snapshot(Path(tmp)/'snapshot', repo)
            self.info.update(source)
            manifest = self.seal()
            with patch.object(stability_gate, 'ROOT', scripts):
                pin = stability_gate.frozen(self.root)
                for field, value in [('inputs_sha256', 'e'*64), ('unpacked_smoke_host', 'darwin-arm64')]:
                    with self.subTest(field=field):
                        old = self.info[field]
                        self.info[field] = value
                        self.seal()
                        with self.assertRaises(ValueError):
                            stability_gate.frozen(self.root)
                        self.info[field] = old
                self.seal()
                (self.root/'swarm-native-demo.tar.gz').unlink()
                with self.assertRaises(ValueError):
                    stability_gate.frozen(self.root)
                self.assertEqual(pin['checksums_sha256'], manifest)
                self.assertEqual(pin['inputs_sha256'], source['inputs_sha256'])

    def test_reject_wrong_source_or_unverified_build(self):
        for key, value in [('head', 'e'*40), ('inputs_sha256', 'b'*64), ('preflight_only', True),
                           ('unpacked_smoke_host', 'darwin-arm64')]:
            original = self.info[key]
            self.info[key] = value
            with self.assertRaises(ValueError):
                check_files(self.root, self.source, self.seal())
            self.info[key] = original

    def test_reject_duplicate_checksum_even_with_pinned_text(self):
        sums = self.root/'SHA256SUMS'
        sums.write_text(sums.read_text()*2)
        with self.assertRaises(ValueError):
            check_files(self.root, self.source, digest(sums))

    def test_reject_wrong_inventory_even_with_consistent_hashes(self):
        def read_build(path):
            _, system, arch = path.name.split('-')
            return dict(GoVersion='go1.26.12', Path='github.com/jyniki/swarm-runtime/cmd/swarmctl',
                        Main=dict(Path='github.com/jyniki/swarm-runtime'), Deps=[],
                        Settings=[dict(Key='GOOS', Value=system), dict(Key='GOARCH', Value=arch)])

        for platform in ('darwin-arm64', 'linux-amd64'):
            binary = self.root/('swarmctl-'+platform)
            sbom = self.root/(binary.name+'.cdx.json')
            data = inventory(read_build(binary), platform, self.info['version'], digest(binary))
            if platform == 'linux-amd64':
                data['components'] = []
            sbom.write_text(json.dumps(data))
            self.info['sha256'][sbom.name] = digest(sbom)
        info = check_files(self.root, self.source, self.seal())
        with self.assertRaisesRegex(ValueError, 'swarmctl-linux-amd64'):
            check_inventories(self.root, info, read_build)


class InventoryTests(unittest.TestCase):
    def setUp(self):
        self.build = dict(GoVersion='go1.26.12', Path='github.com/jyniki/swarm-runtime/cmd/swarmctl',
                          Main=dict(Path='github.com/jyniki/swarm-runtime'),
                          Settings=[dict(Key='GOOS', Value='linux'), dict(Key='GOARCH', Value='amd64')],
                          Deps=[dict(Path='example.org/lib', Version='v1.2.3', Sum='h1:demo')])

    def create(self, platform='linux-amd64'):
        return inventory(self.build, platform, '4.0.0-alpha.1', 'a'*64)

    def test_inventory_links_real_binary_and_modules(self):
        result = self.create()
        self.assertEqual(result['metadata']['component']['licenses'], [{'license': {'id': 'Apache-2.0'}}])
        self.assertEqual(result['metadata']['component']['hashes'][0]['content'], 'a'*64)
        self.assertEqual({v['name'] for v in result['components']}, {'example.org/lib', 'Go standard library'})
        self.assertEqual(result['components'][0]['purl'], 'pkg:golang/example.org/lib@v1.2.3')
        self.assertNotIn('h1:demo', str(result['metadata']))
        with self.assertRaises(ValueError):
            self.create('darwin-arm64')
        self.build['Deps'][0]['Replace'] = dict(Path='/local/replacement')
        with self.assertRaises(ValueError):
            self.create()

    def test_manual_rehearsal_pins_a_clean_commit_without_a_tag(self):
        tool = Path(__file__).resolve().with_name('release_inventory.py')
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            report = root / 'report.json'

            def git(*args):
                return subprocess.check_output(['git', '-c', 'core.hooksPath=/dev/null', *args],
                                               cwd=root, env=git_env(), text=True, timeout=10).strip()

            git('init', '-q')
            git('-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid',
                'commit', '-qm', 'fixture', '--allow-empty')
            revision = git('rev-parse', 'HEAD')

            def check(*args, **changes):
                info = dict(version='4.0.0-alpha.1', head=revision, preflight_only=False)
                report.write_text(json.dumps({**info, **changes}))
                return subprocess.run([sys.executable, '-B', tool, report, '--revision', revision, *args],
                                      cwd=root, env=git_env(), capture_output=True, timeout=10).returncode

            self.assertEqual(check(), 0)
            self.assertEqual(git('tag'), '')
            for changes in (dict(head='b'*40), dict(preflight_only=True), dict(preflight_only=None),
                            dict(version='development')):
                self.assertNotEqual(check(**changes), 0)
            tag = 'v4.0.0-alpha.1'
            self.assertNotEqual(check('--tag', tag), 0)
            git('-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid', 'tag', '-a', '-m', 'fixture', tag)
            self.assertEqual(check('--tag', tag), 0)
            self.assertNotEqual(check('--tag', tag, version='4.0.0'), 0)
            git('-c', 'user.name=Demo', '-c', 'user.email=demo@example.invalid',
                'commit', '-qm', 'different checkout', '--allow-empty')
            self.assertNotEqual(check(), 0)
            self.assertNotEqual(check('--tag', tag), 0)
            revision = git('rev-parse', 'HEAD')
            self.assertEqual(check(), 0)
            self.assertNotEqual(check('--tag', tag), 0)

    def test_tag_and_provenance(self):
        info = dict(version='4.0.0-alpha.1', preflight_only=False, head='d'*40)
        release_tag(info, 'v4.0.0-alpha.1', 'd'*40)
        for tag, head, dirty in [('v4.0.0', 'd'*40, False), ('v4.0.0-alpha.1', 'a'*40, False),
                                 ('v4.0.0-alpha.1', 'd'*40, True)]:
            with self.assertRaises(ValueError):
                release_tag(dict(info, preflight_only=dirty), tag, head)


if __name__ == '__main__':
    unittest.main()
