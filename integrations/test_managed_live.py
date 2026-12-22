"""Exercise the offline gate with simulated clocks; no SSH, systemd or inference."""

import ast
from contextlib import contextmanager, redirect_stdout
import hashlib
import io
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import managed_live as live
import model_chain_orca as orca


SECOND = 10**9


class OfflineTests(unittest.TestCase):
    def test_incomplete_stream_is_not_offline_delivery(self):
        policy = dict(policy_fingerprint="p", controller=dict(group="gc", expected_model="o/c"),
                      worker=dict(group="gw", expected_model="d/w"))
        kinds = ["plan", "worker", "worker", "integration", "review"]
        calls = []
        for i in (1, 2, 3, 5):
            role = "worker" if kinds[i-1] == "worker" else "controller"
            model = policy[role]["expected_model"]
            calls.append(dict(kind=role, attempt_index=i, http_status=200, policy_fingerprint="p",
                              requested_model=policy[role]["group"], sent_model=model, served_model=model[-1]))
        report = dict(runtime=dict(policy=policy), run="r", attempts=[dict(kind=k) for k in kinds],
                      evidence=dict(schema="swarm/4", run_id="r", calls=calls))
        self.assertTrue(live.routes_verified(report))
        calls[0]["failure"] = "response_incomplete"
        self.assertFalse(live.routes_verified(report))

    def test_orca_observes_slow_planning_without_resubmission(self):
        rows = iter([dict(id="one", state="running"), dict(id="one", state="ready")])
        def inspect(*args):
            self.assertEqual(args, ("inspect", "one"))
            return next(rows)
        with patch.object(orca.time, "monotonic", side_effect=[0, 1, 68]), patch.object(orca.time, "sleep"):
            self.assertEqual(orca.observe_delivery(inspect, "one")["state"], "ready")
        with patch.object(orca.time, "monotonic", side_effect=[0, 230]):
            with self.assertRaises(TimeoutError):
                orca.observe_delivery(inspect, "one")

    def test_generated_harness_watchdog(self):
        # Run the actual script sent to the transient service with a fake Runtime.
        argv = ["managed_live.py", "--host", "demo", "--release", "abcdef1",
                "--node-version", "v26.15.0", "--peer-sha256", "a" * 64,
                "--offline-seconds", "300"]
        with patch.object(live.sys, "argv", argv), redirect_stdout(io.StringIO()), patch.object(
            live.subprocess, "check_output", return_value="{}"
        ) as ssh:
            live.main()
        params = ast.literal_eval(ssh.call_args.kwargs["input"].splitlines()[0].split("=", 1)[1])
        self.assertEqual((params[0], params[-1]), ("preflight", 300))
        harness = {}
        exec(params[-2], harness)
        watchdog, hard = live.lifetimes(300)
        self.assertGreater(hard, watchdog + 35)
        for window in (54, 120):
            self.assertGreater(live.lifetimes(window)[0], 210)
        with self.assertRaises(ValueError):
            live.lifetimes(86400)

        @contextmanager
        def service(*args):
            def health(cmd):
                self.assertEqual(cmd, "health")
                return dict(protocol="swarm/4", instance="demo", coordinator={"generation": 1})

            yield health, None, {"SWARM_ADDR": "127.0.0.1:1"}, {}

        exe = Path(live.__file__)
        digest = hashlib.sha256(exe.read_bytes()).hexdigest()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "unit"
            root.mkdir()

            def tick(seconds):
                nonlocal now
                now += 1
                if now == 301:
                    self.assertTrue((root / "ready.json").exists())
                    self.assertTrue((root / "clock-changed").exists())

            now = 0
            with patch.object(live.subprocess, "check_output", return_value="demo"), patch.object(
                live.time, "monotonic", side_effect=lambda: now
            ), patch.object(live.time, "sleep", side_effect=tick), self.assertRaises(TimeoutError):
                # A transient change that has reversed by the time the client reconnects.
                harness["clock_offset"] = lambda: SECOND if now == 20 else 0
                harness["host_service"](root, exe, digest, service, watchdog)
            self.assertGreater(now, 300)
            self.assertLess(now, hard)
            self.assertFalse(root.exists())

    def test_window_is_not_extended_by_reconnect_or_late_delivery(self):
        first = dict(run="r", instance="i", ready_ns=SECOND)

        def assess(window=54, retry=0, duration=None, **changes):
            row = dict(
                run="r", runtime={"instance": "i"}, state="ready", clock_stable=True,
                elapsed_ns=(window + 10) * SECOND, plan_end_ns=4 * SECOND,
                first_worker_ns=5 * SECOND, last_end_ns=52 * SECOND, verified=True,
                duplicate_suppressed=True, original_clean=True, checks_replayed=True, cleanup=True,
            )
            row.update(changes)
            with patch.object(live, "routes_verified", return_value=True):
                return live.assess_offline(
                    row, first, 2 * SECOND, (duration or window) * SECOND, window, retry
                )

        for window in (54, 120, 300):
            self.assertTrue(assess(window))
        self.assertFalse(assess(last_end_ns=57 * SECOND, duration=60))
        self.assertFalse(assess(retry=1))
        self.assertFalse(assess(first_worker_ns=3 * SECOND))
        self.assertFalse(assess(clock_stable=False))
        self.assertFalse(assess(elapsed_ns=5 * SECOND))
        self.assertFalse(assess(duplicate_suppressed=False))
        with self.assertRaises(AssertionError):
            assess(run="other")
        with self.assertRaises(AssertionError):
            assess(runtime={"instance": "other"})


if __name__ == "__main__":
    unittest.main()
