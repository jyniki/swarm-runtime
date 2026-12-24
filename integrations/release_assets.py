"""Build only the explicitly listed release assets from the frozen source tree."""
import gzip
import json
import subprocess
import sys
import tarfile

from fixture import git_env
from install import ALIASES


DEMO = (
    'LICENSE',
    'docs/release.md',
    'integrations/studio_demo.py',
    'integrations/quickstart.py',
    'integrations/acp_demo.py',
    'integrations/fixture.py',
    'docs/multica.md',
    'examples/swarm-demo/ORCA-BOT.md',
    'examples/swarm-demo/app/intervals.py',
    'examples/swarm-demo/app/verify.py',
    'integrations/workbench.py',
    'integrations/orca/install_demo.py',
    'integrations/orca/swarm-demo-mcp',
    'integrations/multica/profile.py',
    'integrations/multica/confirm_cancel.py',
    'integrations/multica/cancel_goal.py',
)


def file_mode(name):
    return 0o755 if name in ('integrations/orca/swarm-demo-mcp', 'bin/swarmctl') else 0o644


def archive(path, prefix, files, links=()):
    """Normalize metadata, including the gzip header, independent of the build machine."""
    with path.open('xb') as raw, gzip.GzipFile(filename='', mode='wb', fileobj=raw, mtime=0) as gz, \
            tarfile.open(fileobj=gz, mode='w', format=tarfile.USTAR_FORMAT) as tar:
        for name, source in files.items():
            if source.is_symlink() or not source.is_file():
                raise ValueError(f'Expected regular release input: {name}')
            entry = tarfile.TarInfo(f'{prefix}/{name}')
            entry.size = source.stat().st_size
            entry.mode = file_mode(name)
            with source.open('rb') as data:
                tar.addfile(entry, data)
        for alias in links:
            entry = tarfile.TarInfo(f'{prefix}/bin/{alias}')
            entry.type, entry.linkname, entry.mode = tarfile.SYMTYPE, 'swarmctl', 0o777
            tar.addfile(entry)


def unpack(path, dest, prefix, files, links=()):
    expected = [f'{prefix}/{name}' for name in files] + [f'{prefix}/bin/{a}' for a in links]
    with tarfile.open(path, 'r:gz') as tar:
        if tar.getnames() != expected:
            raise ValueError(f'Unexpected package contents: {path.name}')
        for entry in tar:
            name = entry.name.removeprefix(prefix+'/')
            if name in files:
                if (not entry.isfile() or entry.mode != file_mode(name) or entry.size != files[name].stat().st_size
                        or tar.extractfile(entry).read() != files[name].read_bytes()):
                    raise ValueError(f'Wrong file in archive: {name}')
            elif not entry.issym() or entry.linkname != 'swarmctl':
                raise ValueError(f'Wrong entry point: {name}')
        # Only the exact files and same-directory links verified above.
        tar.extractall(dest, **({'filter': 'data'} if hasattr(tarfile, 'data_filter') else {}))
    return expected


def package(root, info, packages):
    src = root/'src'
    assets = {}
    contents = {}
    for platform, files in packages.items():
        target = root/f'swarm-runtime-{platform}.tar.gz'
        archive(target, 'swarm-runtime', files, ALIASES)
        contents[target.name] = unpack(target, root/platform, 'swarm-runtime', files, ALIASES)
        assets[target.name] = target
    demo = root/'swarm-native-demo.tar.gz'
    files = {name: src/name for name in DEMO}
    archive(demo, 'swarm-native-demo', files)
    contents[demo.name] = unpack(demo, root, 'swarm-native-demo', files)
    assets[demo.name] = demo

    smoke(root, info['host'], info['version'])
    info.update(package_members=contents, unpacked_smoke_host=info['host'])
    return assets


def installed_commands(root, package, version, env):
    destination = root/'installed tools'
    destination.mkdir()
    state = destination/'state'
    state.mkdir()
    marker = state/'instance'
    marker.write_bytes(b'preserve')
    isolated = dict(env, PATH=str(root/'no-build-tools'))
    installer = [sys.executable, '-I', '-B', package/'install.py']
    for action in ('install', 'uninstall', 'install'):
        subprocess.run([*installer, action, '--bin', destination], cwd=root, env=isolated, check=True, timeout=30)
        if marker.read_bytes() != b'preserve':
            raise ValueError('Instance state changed during installation')
        if action == 'uninstall':
            if list(destination.iterdir()) != [state]:
                raise ValueError('Unexpected files after uninstall')
            continue
        if (destination/'swarmctl').read_bytes() != (package/'bin/swarmctl').read_bytes():
            raise ValueError('Installed Runtime differs from the packaged program')
        for name in ('swarmctl', *ALIASES):
            actual = subprocess.check_output([destination/name, 'version'], cwd=root, env=isolated, text=True, timeout=10)
            if actual.strip() != version:
                raise ValueError(f'Unexpected installed version from {name}')
    print('PASS: packaged install, uninstall and reinstall without build tools, four commands and preserved state')
    return destination


def check_packaged_diagnostic(root, package, installed):
    probe = subprocess.run([sys.executable, '-I', '-B', package/'gateway_check.py'], cwd=root,
                           env={'PATH': str(root/'no-build-tools')}, capture_output=True, timeout=15)
    if probe.returncode != 1 or probe.stderr:
        raise ValueError('Expected an isolated gateway diagnostic without Magpie')
    report = json.loads(probe.stdout)
    if (report['passed'] is not False or report['offline_routing'] != [] or
            report['failures'] != ['probe_unavailable'] or report['error'] != 'FileNotFoundError'):
        raise ValueError('Packaged diagnostic did not identify missing Magpie')
    tools = root/'diagnostic-tools'
    tools.mkdir()
    (tools/'python3').symlink_to(sys.executable)
    result = subprocess.run([installed/'swarmctl', 'gateway-check'], cwd=root,
                            env={'PATH': str(tools), 'HOME': str(root)}, capture_output=True, timeout=15)
    if result.returncode != 1 or json.loads(result.stdout) != report:
        raise ValueError('Installed gateway-check differs from the packaged diagnostic')
    print('PASS: installed and standalone gateway diagnostics detect missing Magpie (no model verification)')


def smoke(root, host, version):
    # Use the extracted binaries and adapters, with no fallback to PATH or src/bin.
    src = root/'src'
    bin_dir = root/host/'swarm-runtime/bin'
    adapter_dir = root/'swarm-native-demo/integrations'
    env = dict(git_env(), HOME=str(root), SWARM_HOME=str(root/'isolated-state'))

    def run(*args, data=None):
        return subprocess.check_output(args, cwd=root, text=True, input=data, env=env, timeout=45).strip()

    for command in ('swarmctl', *ALIASES):
        if run(bin_dir/command, 'version') != version:
            raise ValueError(f'Unexpected version from {command}')
    subprocess.run([sys.executable, '-B', src/'integrations/smoke.py', bin_dir/'swarmctl'],
                   cwd=root, env=env, check=True)
    subprocess.run([sys.executable, '-B', src/'integrations/test_contract.py', bin_dir/'swarmctl'],
                   cwd=root, env=env, check=True)
    installed = installed_commands(root, bin_dir.parent, version, env)
    check_packaged_diagnostic(root, bin_dir.parent, installed)
    trial = root/'quickstart'
    summary = json.loads(run(sys.executable, '-B', adapter_dir/'quickstart.py',
                             '--bin', installed/'swarmctl', '--output', trial))
    if (summary['counts'] != [1, 2, 1] or
            run(sys.executable, '-B', adapter_dir/'quickstart.py', '--verify', trial) != '3 checks passed'):
        raise ValueError('Packaged CLI Demo failed replay')
    run('git', '-C', trial, 'init', '-q')
    run('git', '-C', trial, 'apply', '--index', 'delivery.patch')
    if run(sys.executable, '-B', trial/'verify.py') != '3 checks passed':
        raise ValueError('Independent Git replay failed')
    acp = json.loads(run(sys.executable, '-B', adapter_dir/'acp_demo.py', '--bin', bin_dir/'swarm'))
    if (acp['provider'] != 'acp' or acp['models'] != 'synthetic' or acp['counts'] != [1, 1, 1]
            or not acp['run_id'] or acp['state'] != 'awaiting_review'
            or acp['restored'] is not True or acp['source_clean'] is not True):
        raise ValueError('Packaged ACP Demo did not restore the original Run')
    launcher = run(sys.executable, '-B', adapter_dir/'orca/install_demo.py',
                   '--root', root/'pilot', '--bin', bin_dir/'swarmctl')
    request = dict(jsonrpc='2.0', id=1, method='tools/call',
                   params=dict(name='demo_start', arguments=dict(conversation='package-test')))
    result = json.loads(run(launcher, data=json.dumps(request)+'\n'))['result']
    if result['isError'] or not json.loads(result['content'][0]['text'])['verified']:
        raise ValueError('Packaged Demo did not verify')
    if run(sys.executable, '-B', adapter_dir/'multica/profile.py', 'models') != 'swarm/demo':
        raise ValueError('Packaged profile did not list the Demo model')
    run(sys.executable, '-B', adapter_dir/'multica/confirm_cancel.py', '--help')
    run(sys.executable, '-B', adapter_dir/'multica/cancel_goal.py', '--help')
    run(sys.executable, '-B', adapter_dir/'workbench.py', '--help')
    print(f'PASS: extracted {host} entry points, CLI smoke, ACP session reload, synthetic MCP Run and Multica model listing')
