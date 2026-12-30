import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


class ServiceEnvironmentTest(unittest.TestCase):
    def test_nvm_node_precedes_local_bin_for_codex_and_jcode(self):
        unit = (ROOT / 'deploy/swarmd.service').read_text(encoding='utf-8')
        line = next(row for row in unit.splitlines() if row.startswith('Environment=PATH='))
        paths = line.removeprefix('Environment=PATH=').split(':')
        self.assertLess(paths.index('%h/.nvm/versions/node/v26.15.0/bin'), paths.index('%h/.local/bin'))
        self.assertIn('/usr/bin', paths)


if __name__ == '__main__':
    unittest.main()
