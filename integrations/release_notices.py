"""Reproduce distribution notices from the target's verified offline Go build."""
import hashlib
import json
from pathlib import Path
import re
import subprocess


NOTICE = 'THIRD_PARTY_NOTICES.txt'
MODULE_FILE = re.compile(r'(?:LICENSE|LICENCE|COPYING|NOTICE|COPYRIGHT|PATENTS|AUTHORS)(?:[._-][a-z0-9_.-]+)?', re.I)


def render_notices(build, goroot, modules, vendors):
    sections = [b'Swarm Runtime | Third-party notices\n'
                b'Upstream notices may also describe components not linked into this program.\n']

    def include(label, path):
        if path.is_symlink() or not path.is_file() or not 0 < path.stat().st_size <= 2**20:
            raise ValueError(f'Missing or invalid notice: {label} / {path.name}')
        data = path.read_bytes()
        if not data.strip() or b'\0' in data:
            raise ValueError(f'Invalid notice: {label} / {path.name}')
        sections.append(f'\n===== {label} / {path.name} =====\n\n'.encode() + data + b'\n')

    go_license = goroot/'LICENSE'
    if goroot.name == 'libexec' and not go_license.exists() and not go_license.is_symlink():
        go_license = goroot.parent/'LICENSE'
    include(build['GoVersion'], go_license)
    include(build['GoVersion'], goroot/'PATENTS')
    for name in sorted(vendors):
        root = goroot/'src'/name
        include(name, root/'LICENSE')
        if (root/'PATENTS').is_file():
            include(name, root/'PATENTS')

    linked = {d['Path']: (d['Version'], d['Sum']) for d in build['Deps']}
    if linked != {name: (version, checksum) for name, (version, checksum, _) in modules.items()}:
        raise ValueError('Linked modules differ from the notice sources')
    for name, (version, _, root) in sorted(modules.items()):
        label = f'{name}@{version}'
        include(label, root/'LICENSE')
        for path in sorted(root.iterdir()):
            if path.name != 'LICENSE' and MODULE_FILE.fullmatch(path.name):
                include(label, path)
    return b''.join(sections)


def runtime_files(src, binary, build, platform, go, env):
    system, arch = platform.split('-')
    target = dict(env, GOOS=system, GOARCH=arch, CGO_ENABLED='0')

    def output(*args):
        return subprocess.check_output([go, *args], env=target, cwd=src, text=True).splitlines()

    goroot, version = output('env', 'GOROOT', 'GOVERSION')
    if version != build['GoVersion']:
        raise ValueError('Go notice source version differs from the binary')
    goroot = Path(goroot)
    template = ('{{if .Module}}{{if not .Module.Main}}{{.Module.Path}} {{.Module.Version}} '
                '{{.Module.Sum}} {{.Module.Dir}}{{end}}{{else}}{{.ImportPath}}{{end}}')
    modules, vendors = {}, set()
    for line in set(output('list', '-deps', '-f', template, './cmd/swarmctl')):
        if line.startswith('vendor/'):
            directory = Path(line)
            while directory != Path('vendor') and not (goroot/'src'/directory/'LICENSE').is_file():
                directory = directory.parent
            if directory == Path('vendor'):
                raise ValueError(f'Missing Go vendored license: {line}')
            vendors.add(str(directory))
        elif ' ' in line:
            name, revision, checksum, path = line.split(' ', 3)
            modules[name] = (revision, checksum, Path(path))
    notices = src.parent/f'{platform}-{NOTICE}'
    with notices.open('xb') as stream:
        stream.write(render_notices(build, goroot, modules, vendors))
    manifest = src.parent/f'{platform}-package.json'
    with manifest.open('x') as stream, binary.open('rb') as program:
        print(json.dumps(dict(platform=platform, sha256=hashlib.file_digest(program, 'sha256').hexdigest())), file=stream)
    return {'bin/swarmctl': binary, 'LICENSE': src/'LICENSE', NOTICE: notices,
            'gateway_check.py': src/'integrations/gateway_check.py',
            'install.py': src/'integrations/install.py', 'package.json': manifest, 'INSTALL.md': src/'docs/INSTALL.md'}
