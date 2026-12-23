"""Check the Go production import graph, excluding test-only fault injection."""
import subprocess
import sys
from pathlib import Path


def check(go):
    roadmap = Path(__file__).resolve().parents[1] / 'docs' / 'studio-roadmap.md'
    text = roadmap.read_text()
    if '0.10.0-alpha.5' not in text or '0.10.0-alpha.1' in text:
        raise SystemExit('Studio roadmap does not identify the current paired candidate')
    def output(*args):
        return subprocess.check_output([go, *args], text=True).strip()

    module = output('list', '-m')
    store = module + '/internal/store'
    engine = module + '/internal/engine'
    template = '{{.ImportPath}}|{{join .Imports " "}}|{{join .Deps " "}}'
    packages = output('list', '-f', template, './...').splitlines()
    failures = []
    for row in packages:
        path, imports, deps = row.split('|')
        direct = set(imports.split())
        if path != store:
            for dep in direct & {'database/sql', 'modernc.org/sqlite'}:
                failures.append(f'{path} directly imports {dep}')
        if path.startswith(module + '/pkg/') or path.startswith(module + '/internal/') and path not in {store, engine}:
            for dep in set(deps.split()) & {engine, store, 'database/sql', 'modernc.org/sqlite'}:
                failures.append(f'{path} depends on {dep}')
    if failures:
        raise SystemExit('\n'.join(sorted(failures)))
    print(f'PASS: {len(packages)} Go packages; SQL confined to store, public and policy packages independent')


if __name__ == '__main__':
    check(sys.argv[1] if len(sys.argv) > 1 else 'go')
