import argparse
import json
from pathlib import Path
import re
import subprocess
from urllib.parse import quote


def inventory(build, platform, version, sha256):
    settings = {item['Key']: item['Value'] for item in build['Settings']}
    if (build['Main']['Path'] != 'github.com/jyniki/swarm-runtime'
            or build['Path'] != build['Main']['Path'] + '/cmd/swarmctl'
            or platform != settings['GOOS'] + '-' + settings['GOARCH']
            or not re.fullmatch('[a-f0-9]{64}', sha256)):
        raise ValueError('Unexpected release binary')
    components = []
    for dep in sorted(build['Deps'], key=lambda d: d['Path']):
        if dep.get('Replace') or not dep.get('Version') or not dep.get('Sum'):
            raise ValueError('Release requires pinned Go modules without replacements')
        name, revision = dep['Path'], dep['Version']
        components.append(dict(type='library', name=name, version=revision,
                               purl=f'pkg:golang/{quote(name)}@{quote(revision, safe="")}',
                               properties=[dict(name='go:module:sum', value=dep['Sum'])]))
    components.append(dict(type='library', name='Go standard library', version=build['GoVersion']))
    application = dict(type='application', name='swarmctl-' + platform, version=version,
                       licenses=[dict(license=dict(id='Apache-2.0'))],
                       hashes=[dict(alg='SHA-256', content=sha256)])
    return dict(bomFormat='CycloneDX', specVersion='1.6', version=1,
                metadata=dict(component=application), components=components)


def release_revision(info, revision):
    if (info['preflight_only'] is not False or info['head'] != revision
            or not re.fullmatch('[0-9a-f]{40}', revision)
            or not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?', info['version'])):
        raise ValueError('Expected a clean, versioned build at the requested revision')


def release_tag(info, tag, revision):
    release_revision(info, revision)
    if tag != 'v' + info['version']:
        raise ValueError('Release tag and version mismatch')


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('report', type=Path)
    parser.add_argument('--revision', required=True)
    parser.add_argument('--tag')
    args = parser.parse_args()
    info = json.loads(args.report.read_text())
    release_revision(info, args.revision)

    def commit(ref):
        return subprocess.check_output(['git', 'rev-parse', '--verify', ref + '^{commit}'], text=True).strip()

    if commit('HEAD') != args.revision:
        parser.error('checkout differs from requested revision')
    if args.tag is not None:
        release_tag(info, args.tag, args.revision)
        if commit('refs/tags/' + args.tag) != args.revision:
            parser.error('tag differs from requested revision')


if __name__ == '__main__':
    main()
