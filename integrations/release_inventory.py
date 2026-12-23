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


def release_tag(info, tag, revision):
    if (info['preflight_only'] or tag != 'v' + info['version'] or info['head'] != revision
            or not re.fullmatch('[0-9a-f]{40}', revision)):
        raise ValueError('Release tag, version or source revision mismatch')


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('report', type=Path)
    parser.add_argument('tag')
    args = parser.parse_args()
    if not re.fullmatch(r'v[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?', args.tag):
        parser.error('expected a version tag')
    rev = subprocess.check_output(['git', 'rev-parse', '--verify', 'refs/tags/' + args.tag + '^{commit}'], text=True)
    release_tag(json.loads(args.report.read_text()), args.tag, rev.strip())


if __name__ == '__main__':
    main()
