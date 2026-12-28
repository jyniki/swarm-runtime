#!/usr/bin/env python3
"""Keep the active product surface free of removed routing brands and names."""

import re
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
TEXT_SUFFIXES = {'.go', '.py', '.md', '.json', '.toml', '.yml', '.yaml', '.sh', '.swift'}
SCAN_ROOTS = ('cmd', 'internal', 'pkg', 'integrations', 'deploy', 'examples', 'docs')
ROOT_FILES = ('Makefile',)
LOCAL_PATH = re.compile(r'/(?:Users|home|var/folders)/[\w.-]+/|[A-Za-z]:[\\/]Users[\\/][\w.-]+[\\/]', re.I)

# Keep the removed names out of this file's source too, while still checking for them.
REMOVED = ('mag' + 'pie', 'swarm-' + 'auto')
IGNORED_PARTS = {'.git', '.build', 'archive', 'archives', 'dist', 'outputs'}


def files():
    paths = [ROOT / name for name in ROOT_FILES]
    paths.extend(ROOT.glob('*.md'))
    for root_name in SCAN_ROOTS:
        root = ROOT / root_name
        if not root.exists():
            continue
        paths.extend(path for path in root.rglob('*') if path.is_file())
    for path in sorted(set(paths)):
        if path.name != 'Makefile' and path.suffix.lower() not in TEXT_SUFFIXES:
            continue
        relative = path.relative_to(ROOT)
        if any(part.lower() in IGNORED_PARTS for part in relative.parts):
            continue
        yield path


def main():
    violations = []
    for path in files():
        try:
            text = path.read_text(encoding='utf-8')
        except UnicodeDecodeError:
            continue
        if path.suffix == '.md':
            for line, content in enumerate(text.splitlines(), 1):
                if LOCAL_PATH.search(content):
                    violations.append(f'{path.relative_to(ROOT)}:{line}: local machine path')
        lowered = text.lower()
        for removed in REMOVED:
            if removed in lowered:
                violations.append(f'{path.relative_to(ROOT)}: {removed}')
    if violations:
        raise SystemExit('Product hygiene violations:\n' + '\n'.join(violations))
    print(f'PASS: active product surface has no removed identifiers or local documentation paths ({sum(1 for _ in files())} files)')


if __name__ == '__main__':
    main()
