"""No SSH or models. Supply a native binary to also exercise the generated monitor locally."""

import ast
from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from unittest.mock import patch

import managed_soak as soak


def simulated_day(interrupt=False):
    now = 0
    record = {}

    def sleep(seconds):
        nonlocal now
        now += 120 if interrupt else seconds

    with patch.object(soak.time, "time", side_effect=lambda: now), patch.object(
        soak.time, "monotonic", side_effect=lambda: now
    ), patch.object(soak.time, "sleep", side_effect=sleep):
        try:
            soak.observe(lambda: None, record.update, soak.DAY)
        except RuntimeError:
            assert interrupt and record["samples"] == 1
        else:
            assert not interrupt and record["elapsed_seconds"] == soak.DAY
            assert record["samples"] == 1441 and record["peak_gap_seconds"] == 60


def slow_first_sample():
    now = 0
    samples = []

    def check():
        nonlocal now
        if not samples:
            now += .5
        samples.append(now)

    def sleep(seconds):
        nonlocal now
        assert seconds > 0
        now += seconds

    with patch.object(soak.time, "time", side_effect=lambda: now), patch.object(
        soak.time, "monotonic", side_effect=lambda: now
    ), patch.object(soak.time, "sleep", side_effect=sleep):
        soak.observe(check, lambda **row: None, .25, period=.125)
        assert samples[-1] - samples[0] >= .25, samples


def smoke(exe):
    expected = soak.fingerprint(exe)
    argv = ["managed_soak.py", "--host", "demo", "--release", "abcdef1", "--peer-sha256", expected]
    with patch.object(soak.sys, "argv", argv + ["--start"]), redirect_stdout(io.StringIO()), patch.object(
        soak.subprocess, "check_output", return_value='{"state":"starting"}'
    ) as ssh:
        soak.main()
    tag, release, digest, script = ast.literal_eval(ssh.call_args.kwargs["input"].splitlines()[0].split("=", 1)[1])
    assert expected == digest
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        script = script.replace("duration=DAY, period=PERIOD", "duration=.25, period=.05")
        assert "duration=.25" in script
        harness = root / "monitor.py"
        harness.write_text(script)
        soak.publish(root, dict(id=tag, release=release, sha256=digest, state="starting", duration=.25))
        env = dict(HOME=str(root), TMPDIR=str(root), PATH="/usr/bin:/bin")
        subprocess.run([sys.executable, "-I", "-B", harness, exe], cwd=root, env=env, check=True, timeout=45)
        report = json.loads((root / "report.json").read_text())
        assert report["state"] == "passed" and report["cleanup"] and report["samples"] >= 2, report
        assert report["attempts_used"] == [2, 2, 3] and len(set(report["boots"])) == 2
        assert report["final_cursor"] > report["pending_cursor"] and report["model_requests"] == 0
        assert report["duplicate_suppressed"] and report["checks_replayed"]
        assert list(root.iterdir()) == [root / "report.json"]
        print("PASS: accelerated local Demo, not a 24h soak:", json.dumps(report))


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("assertions required")
    simulated_day()
    simulated_day(interrupt=True)
    slow_first_sample()
    print("PASS: simulated 24h coverage and rejection of an observation gap")
    if len(sys.argv) == 2:
        smoke(Path(sys.argv[1]).resolve(strict=True))
