import unittest
from release_inventory import inventory, release_tag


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
