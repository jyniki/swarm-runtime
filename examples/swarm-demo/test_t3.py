"""Check T3 with optional host controls and explicit cross-client MCP bindings."""
import os
from pathlib import Path
import sys

from test_gateway import verify_mcp

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'integrations'))
from acp_demo import exercise


if __name__ == '__main__':
    controls = None
    if os.getenv('SWARM_TEST_T3_CONTROLS') == '1':
        import t3_controls as controls
    command = os.getenv('SWARM_TEST_BIN', ROOT / 'bin/swarmctl')
    exercise(command, host=True, controls=controls, interop=verify_mcp)
    print('PASS: T3 → Go ACP, 100 cases + integration, follow-up, host restart, same thread & Run, clean checkout')
