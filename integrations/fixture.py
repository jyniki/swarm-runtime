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
    env = ({k: v for k, v in os.environ.items() if not k.startswith('GIT_')}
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
