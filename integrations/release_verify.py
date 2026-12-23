import argparse
import json
from pathlib import Path
import subprocess
import tempfile

from release_assets import ALIASES, DEMO, smoke, unpack
from release_check import TARGETS, build_env, digest, snapshot
from release_inventory import inventory
from release_notices import runtime_files


def check_files(folder, source, pin):
    assets = {'swarm-native-demo.tar.gz'}
    for target in TARGETS:
        assets.update((f'swarmctl-{target}', f'swarmctl-{target}.cdx.json', f'swarm-runtime-{target}.tar.gz'))
    files = list(folder.iterdir())
    if ({f.name for f in files} != assets | {'SHA256SUMS', 'local-check.json'}
            or any(f.is_symlink() or not f.is_file() for f in files)):
        raise ValueError('Expected the complete release directory and no extra files')
    sums = folder/'SHA256SUMS'
    if digest(sums) != pin:
        raise ValueError('Release checksum list changed after the build')
    hashes = {name: digest(folder/name) for name in assets}
    report = folder/'local-check.json'
    entries = {**hashes, report.name: digest(report)}
    if sorted(sums.read_text().splitlines()) != sorted(f'{value}  {name}' for name, value in entries.items()):
        raise ValueError('Release checksums do not match the downloaded files')
    info = json.loads(report.read_text())
    if (source['preflight_only'] is not False or info['preflight_only'] is not False
            or info['head'] != source['head'] or info['inputs_sha256'] != source['inputs_sha256']
            or info['sha256'] != hashes or info['host'] not in TARGETS
            or info['unpacked_smoke_host'] != info['host']
            or info['cross_compiled_only'] != [t for t in TARGETS if t != info['host']]):
        raise ValueError('Release does not match the clean source snapshot or build host')
    return info


def check_inventories(folder, info, read_build):
    for target in TARGETS:
        name = 'swarmctl-'+target
        supplied = json.loads((folder/(name+'.cdx.json')).read_text())
        expected = inventory(read_build(folder/name), target, info['version'], info['sha256'][name])
        if supplied != expected:
            raise ValueError(f'Inventory does not describe {name}')


def verify_rebuild(src, hashes, go):
    env = build_env()
    subprocess.run([go, 'mod', 'verify'], cwd=src, env=env, check=True)
    subprocess.run(['make', 'linux', 'darwin', 'GO='+go], cwd=src, env=env, check=True)
    for target in TARGETS:
        name = 'swarmctl-'+target
        if digest(src/'bin'/name) != hashes[name]:
            raise ValueError(f'Rebuilt {name} differs from the release; check source and Go toolchain')


def verify(folder, pin, host, go, source_repo):
    env = build_env()
    actual = '-'.join(subprocess.check_output([go, 'env', 'GOHOSTOS', 'GOHOSTARCH'], env=env, text=True).splitlines())
    if actual != host:
        raise ValueError(f'Expected {host}, running on {actual}')
    with tempfile.TemporaryDirectory(prefix='swarm-native-check-') as tmp:
        root = Path(tmp).resolve()
        source = snapshot(root/'src', repo=source_repo)
        info = check_files(folder, source, pin)

        def read_build(path):
            return json.loads(subprocess.check_output([go, 'version', '-m', '-json', path], env=env))

        check_inventories(folder, info, read_build)
        verify_rebuild(root/'src', info['sha256'], go)
        members = {}
        for target in TARGETS:
            name = f'swarm-runtime-{target}.tar.gz'
            binary = folder/f'swarmctl-{target}'
            files = runtime_files(root/'src', binary, read_build(binary), target, go, env)
            members[name] = unpack(folder/name, root/target, 'swarm-runtime', files, ALIASES)
        demo = 'swarm-native-demo.tar.gz'
        files = {name: root/'src'/name for name in DEMO}
        members[demo] = unpack(folder/demo, root, 'swarm-native-demo', files)
        if members != info['package_members']:
            raise ValueError('Archive contents differ from the build report')
        smoke(root, host, info['version'])
        print(json.dumps(dict(head=info['head'], version=info['version'], native_host=host,
                              binary_sha256=info['sha256']['swarmctl-'+host], checksums_sha256=pin)))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description='Verify the original release assets on a native runner')
    parser.add_argument('directory', type=Path)
    parser.add_argument('--checksums-sha256', required=True)
    parser.add_argument('--host', choices=TARGETS, required=True)
    parser.add_argument('--go', default='go')
    parser.add_argument('--source', type=Path, default=Path.cwd())
    args = parser.parse_args()
    if not __debug__:
        parser.error('Python assertions must be enabled')
    verify(args.directory.resolve(strict=True), args.checksums_sha256, args.host, args.go,
           args.source.resolve(strict=True))
