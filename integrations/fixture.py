"""Shared boundaries for local synthetic checks."""
import os
from pathlib import Path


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


def without_provider_keys():
    return {name: value for name, value in os.environ.items()
            if name not in ('SWARM_CONTROLLER_KEY', 'SWARM_WORKER_KEY', 'SWARM_CLASSIFIER_KEY')}


def demo_providers(home):
    import json
    import os
    import re
    import stat

    def unique_fields(pairs):
        result = dict(pairs)
        if len(result) != len(pairs):
            raise ValueError('Duplicate provider field')
        return result

    path = home/'.config/swarm/providers.json'
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)) as stream:
        meta = os.fstat(stream.fileno())
        if not stat.S_ISREG(meta.st_mode) or meta.st_uid != os.getuid() or meta.st_mode & 0o022:
            raise ValueError('Expected host-owned provider endpoints')
        providers = json.load(stream, object_pairs_hook=unique_fields)
    roles = {'classifier', 'controller', 'worker'}
    models = {role + '_model' for role in roles}
    if (not isinstance(providers, dict) or set(providers) != roles | models
            or not all(isinstance(value, str) and value.strip() for value in providers.values())):
        raise ValueError('Invalid provider endpoints or model fields')
    for key in models:
        model = providers[key]
        provider, _, identifier = model.partition('/')
        if (len(model) > 128 or provider.lower() == 'group' or identifier == 'unknown'
                or not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9._:-]*(/[A-Za-z0-9][A-Za-z0-9._:-]*)+', model)):
            raise ValueError('Invalid provider model')
    keys = {f'SWARM_{role.upper()}_KEY' for role in roles}
    if not all(os.getenv(name, '').strip() for name in keys):
        raise ValueError('Missing host provider environment')
    return providers, {name:os.environ[name] for name in keys}
