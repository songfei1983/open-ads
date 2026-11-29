import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location("release_load", Path(__file__).with_name("release-load.py"))
release_load = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release_load)


class ReleaseLoadTests(unittest.TestCase):
    def test_replay_requires_original_settlement(self):
        for state in ("delivered", "quarantined", "rejected", "pending"):
            with self.subTest(state=state):
                complete = state == "delivered"
                counts = {
                    "spend": [1, 4200] if complete else [0, 0],
                    "payable": [1, 4200], "events": [1],
                    "outbox": {
                        "created": 1, "delivered": int(complete),
                        "quarantined_or_rejected": int(state in ("quarantined", "rejected")),
                    },
                }
                with patch.object(release_load, "ledger_counts", return_value=counts):
                    result, _ = release_load.drain(None, ["synthetic"], "replay", 0, 4200)
                self.assertEqual(result, complete)

    def test_container_cleanup_preserves_measurement_and_fails_check(self):
        load = {"sent": 6000, "written_in_window": 6000, "transport_errors": {}, "outcomes": {"duplicate": 6000},
                "groups": {"impression": {"mismatched": 0}}}
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            with (
                patch.object(release_load.subprocess, "check_output",
                             side_effect=["/tmp/openads-load.synthetic", json.dumps(load)]),
                patch.object(release_load.subprocess, "run",
                             return_value=subprocess.CompletedProcess([], 1)),
            ):
                result, checks = release_load.run_load(
                    directory / "sdk-load", directory, "replay", {}, 20, [], None, "sandbox")
        self.assertEqual(result["sent"], 6000)
        self.assertTrue(checks["expected_outcomes"])
        self.assertFalse(checks["load_cleanup_succeeded"])

    def test_failed_preparation_keeps_bounded_attempt_counts(self):
        class NoFillSandbox:
            def post(self, *args, **kwargs):
                return {"status": "no_fill"}

        setup = {}
        with self.assertRaisesRegex(RuntimeError, "placement did not fill"):
            release_load.prepare(NoFillSandbox(), "replay",
                                 {"placement": "synthetic", "origin": "https://synthetic.test"},
                                 1, setup)
        self.assertEqual(setup, {"ad_requests": 3, "no_fills": 3})

    def test_attempts_do_not_replace_in_window_network_writes(self):
        load = {"sent": 6000, "written_in_window": 5999, "transport_errors": {},
                "outcomes": {"duplicate": 6000}, "groups": {"impression": {"mismatched": 0}}}
        with tempfile.TemporaryDirectory() as name:
            directory = Path(name)
            with patch.object(release_load.subprocess, "check_output", return_value=json.dumps(load)):
                _, checks = release_load.run_load(
                    directory / "sdk-load", directory, "replay", {}, 20, [], None)
        self.assertTrue(checks["sent_target"])
        self.assertFalse(checks["written_target"])


if __name__ == "__main__":
    unittest.main()
