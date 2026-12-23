import json
from pathlib import Path
import tempfile
import unittest
from release_check import digest
from release_inventory import inventory, release_tag
from release_verify import check_files, check_inventories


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
        self.assertEqual(result['metadata']['component']['hashes'][0]['content'], 'a'*64)
        self.assertEqual({v['name'] for v in result['components']}, {'example.org/lib', 'Go standard library'})
        self.assertEqual(result['components'][0]['purl'], 'pkg:golang/example.org/lib@v1.2.3')
        self.assertNotIn('h1:demo', str(result['metadata']))
        with self.assertRaises(ValueError):
            self.create('darwin-arm64')
        self.build['Deps'][0]['Replace'] = dict(Path='/local/replacement')
        with self.assertRaises(ValueError):
            self.create()

    def test_tag_and_provenance(self):
        info = dict(version='4.0.0-alpha.1', preflight_only=False, head='d'*40)
        release_tag(info, 'v4.0.0-alpha.1', 'd'*40)
        for tag, head, dirty in [('v4.0.0', 'd'*40, False), ('v4.0.0-alpha.1', 'a'*40, False),
                                 ('v4.0.0-alpha.1', 'd'*40, True)]:
            with self.assertRaises(ValueError):
                release_tag(dict(info, preflight_only=dirty), tag, head)


if __name__ == '__main__':
    unittest.main()
