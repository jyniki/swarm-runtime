"""Exercise a generated peer entrypoint without SSH, models or an installed Runtime."""

import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

from dual_node import NODE_WRAPPER, peer_runner
from route_fixture import KEYS, endpoints


def main():
    if not __debug__:
        raise SystemExit("assertions required")
    with tempfile.TemporaryDirectory(prefix="swarm-pin-") as tmp:
        home = Path(tmp).resolve()
        release = "abc1234"
        exe = home / ".local/opt/swarm" / release / "swarmctl"
        exe.parent.mkdir(parents=True)
        trusted = Path("/bin/echo")
        digest = hashlib.sha256(trusted.read_bytes()).hexdigest()
        entry = home / "node"
        entry.write_text(peer_runner(release, digest) + NODE_WRAPPER)

        config = home / '.config/swarm/providers.json'
        config.parent.mkdir(parents=True)
        config.write_text(json.dumps(endpoints('https://demo.invalid/v1')))
        config.chmod(0o600)

        def invoke(op):
            return subprocess.run(
                [sys.executable, "-I", "-B", entry, op],
                env={"HOME": str(home), "PATH": "/usr/bin:/bin", **KEYS},
                input=b'{"Task":{"id":"sample"}}',
                timeout=5,
                capture_output=True,
            )

        shutil.copy(trusted, exe)
        if sys.platform == "linux":
            # Execute the opened inode through /proc as on the real SSH peer.
            for op in ["node-probe", "node-exec", "node-worker", "node-receipt"]:
                result = invoke(op)
                assert result.returncode == 0 and result.stdout == (op + "\n").encode(), result.stderr
        # Swap after creating the wrapper, even leaving a viable default installation.
        default = home / ".local/bin/swarmctl"
        default.parent.mkdir(parents=True)
        default.symlink_to(trusted)
        exe.write_bytes(b"changed")
        for op in ["node-probe", "node-exec", "node-worker", "node-receipt"]:
            result = invoke(op)
            assert result.returncode and b"unexpected peer binary" in result.stderr and not result.stdout
        exe.unlink()
        exe.symlink_to(trusted)
        result = invoke("node-probe")
        assert result.returncode and b"unexpected release symlink" in result.stderr
    print(
        "PASS: peer drift and symlink rejection, no fallback; Linux FD execution:",
        sys.platform == "linux",
    )


if __name__ == "__main__":
    main()
