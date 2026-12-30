"""Shared boundaries for local synthetic checks."""
import os
import re
import time
from datetime import datetime
from pathlib import Path


def settled_block(ctl, row, deadline):
    def identity(snapshot):
        return (snapshot['id'], snapshot['state'], snapshot['model_failure'],
                [(a['id'], a.get('revision'), a.get('epoch')) for a in snapshot.get('attempts', [])])

    initial = identity(row)
    while any(a['status'] == 'running' for a in row.get('attempts', [])):
        if time.monotonic() >= deadline:
            raise TimeoutError('blocked attempt did not settle')
        time.sleep(0.1)
        before = row
        row = ctl('inspect', row['id'])
        if identity(row) != initial:
            raise RuntimeError('blocked run or attempt identity changed')
        for old, new in zip(before['attempts'], row['attempts'], strict=True):
            if old['status'] != 'running' and old != new:
                raise RuntimeError('settled attempt changed')
    return row


def worker_overlap_ns(workers):
    def stamp(value):
        match = re.fullmatch(r'(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?Z', value)
        assert match, 'expected a Runtime UTC timestamp'
        seconds = int(datetime.fromisoformat(match[1] + '+00:00').timestamp())
        return seconds * 1_000_000_000 + int((match[2] or '').ljust(9, '0'))

    assert len(workers) == 2, 'expected two workers'
    overlap = min(stamp(a['ended']) for a in workers) - max(stamp(a['started']) for a in workers)
    assert overlap > 0, 'worker execution windows do not overlap'
    return overlap


def binary(path=None):
    if not __debug__:
        raise SystemExit('Run checks with Python assertions enabled')
    exe = Path(path) if path is not None else Path(__file__).resolve().parents[1]/'bin/swarmctl'
    if not exe.is_file() or not os.access(exe, os.X_OK):
        raise SystemExit(f'No executable at {exe}; run make build or specify a binary')
    return exe.resolve(strict=True)


def git_env(*, live=False):
    # Git hook and worktree variables override cwd. Never point fixture Git
    # commands at the caller's index, object store, templates or checkout.
    env = ({k: v for k, v in without_provider_keys().items() if not k.startswith('GIT_')}
           if live else {'PATH': os.environ['PATH']})
    env.update(GIT_CONFIG_GLOBAL='/dev/null', GIT_CONFIG_NOSYSTEM='1',
               GIT_TERMINAL_PROMPT='0', GIT_NO_LAZY_FETCH='1', GIT_NO_REPLACE_OBJECTS='1')
    return env


def fixture_env(root, state, port, *, live=False):
    env = git_env(live=live)
    if not live:
        env.update(HOME=str(root), NO_PROXY='127.0.0.1,localhost')
    env.update(SWARM_HOME=str(state), SWARM_ADDR=f'127.0.0.1:{port}')
    return env


def without_provider_keys(environment=None):
    source = os.environ if environment is None else environment
    return {name: value for name, value in source.items()
            if name not in ('OPENAI_API_KEY', 'DEEPSEEK_API_KEY')
            and not (name.startswith('SWARM_') and name.endswith('_KEY'))}


def provider_arguments(sources):
    return [part for role, source in (sources or {}).items() if source.endswith('_API_KEY')
            for part in (f'--{role}-key-env', source)]


def add_source_options(parser):
    for role in ('controller', 'worker'):
        parser.add_argument(f'--{role}-key-env', action='append', metavar='NAME',
                            help=f'Use OPENAI_API_KEY or DEEPSEEK_API_KEY for the matching official {role} endpoint')


def selected_sources(parser, args):
    sources = {}
    for role in ('controller', 'worker'):
        selected = getattr(args, role + '_key_env')
        if selected is None:
            continue
        if len(selected) != 1 or selected[0] not in ('OPENAI_API_KEY', 'DEEPSEEK_API_KEY'):
            parser.error(f'--{role}-key-env requires one official variable name, not a credential')
        sources[role] = selected[0]
    return sources


def demo_keys(key_sources=None):
    import os

    def valid(value):
        if not value or len(value) > 16384 or not value.isascii() or not value.isprintable() or ' ' in value:
            return False
        lower = value.lower()
        return (not lower.startswith('eyj') and len([part for part in value.split('.') if part]) < 3 and
                lower not in {'dummy', 'placeholder', 'unused', 'none', 'not-needed', 'empty', 'local', 'gateway'})

    result = {}
    for role in ('controller', 'worker'):
        name = f'SWARM_{role.upper()}_KEY'
        source = (key_sources or {}).get(role, name)
        if source not in (name, 'OPENAI_API_KEY', 'DEEPSEEK_API_KEY'):
            raise ValueError('Unsupported provider key source')
        value = os.getenv(source, '')
        result[source] = value if valid(value) else None
    return result


def demo_providers(home, *, check_keys=True, provider_file=None, key_sources=None):
    import json
    import os
    import re
    import stat

    def unique_fields(pairs):
        result = dict(pairs)
        if len(result) != len(pairs):
            raise ValueError('Duplicate provider field')
        return result

    path = home/'.config/swarm/providers.json' if provider_file is None else provider_file
    if not path.is_absolute() or '..' in path.parts:
        raise ValueError('Expected absolute provider file path')
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)) as stream:
        meta = os.fstat(stream.fileno())
        if not stat.S_ISREG(meta.st_mode) or meta.st_uid != os.getuid() or meta.st_mode & 0o022 or meta.st_size > 16384:
            raise ValueError('Expected host-owned provider endpoints')
        raw = stream.read(16385)
        if len(raw) > 16384:
            raise ValueError('Provider file too large')
        providers = json.loads(raw, object_pairs_hook=unique_fields)
    roles = {'controller', 'worker'}
    key_fields = {'controller_key', 'worker_key'}
    models = {role + '_model' for role in roles}
    protocols = {role + '_protocol' for role in roles}
    fields = roles | models | protocols
    if not isinstance(providers, dict) or not set(providers).issubset(fields | key_fields) or not fields.issubset(providers):
        raise ValueError('Invalid provider endpoints, models or protocols')
    direct_keys = key_fields.issubset(providers)
    if bool(set(providers) & key_fields) != direct_keys or not all(isinstance(value, str) and value.strip() for value in providers.values()):
        raise ValueError('Invalid provider endpoints, models or protocols')
    if (providers['controller_protocol'] != 'responses'
            or providers['worker_protocol'] not in ('responses', 'chat/completions', 'messages')):
        raise ValueError('Invalid provider protocol')
    messages_url = 'https://api.deepseek.com/anthropic'
    if providers['worker_protocol'] == 'messages':
        endpoint = providers['worker']
        local = re.fullmatch(r'https?://(?:localhost|127\.0\.0\.1|\[::1\])(?::([0-9]{1,5}))?/anthropic/?', endpoint)
        if (not providers['worker_model'].startswith('deepseek/')
                or endpoint not in (messages_url, messages_url + '/') and not (local and 0 < int(local[1] or '1') <= 65535)):
            raise ValueError('Invalid messages binding')
    for key in models:
        model = providers[key]
        provider, _, identifier = model.partition('/')
        if (len(model) > 128 or provider.lower() in ('group', 'unknown') or identifier == 'unknown'
                or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._:-]*(/[A-Za-z0-9][A-Za-z0-9._:-]*)+', model)):
            raise ValueError('Invalid provider model')
    for role, source in (key_sources or {}).items():
        if role not in roles:
            raise ValueError('Invalid provider role')
        if source == 'provider_file' and direct_keys:
            continue
        if source == f'SWARM_{role.upper()}_KEY':
            continue
        if source not in ('OPENAI_API_KEY', 'DEEPSEEK_API_KEY'):
            raise ValueError('Unsupported provider key source')
        service = source.removesuffix('_API_KEY').lower()
        endpoint = messages_url if providers[role + '_protocol'] == 'messages' else f'https://api.{service}.com/v1'
        if providers[role] not in (endpoint, endpoint + '/') or not providers[role + '_model'].startswith(service + '/'):
            raise ValueError('Official key requires matching service and model')
    if direct_keys:
        return providers, {}
    if not check_keys:
        return providers, {}
    keys = demo_keys(key_sources)
    if not all(keys.values()):
        raise ValueError('Missing host provider environment')
    return providers, keys
