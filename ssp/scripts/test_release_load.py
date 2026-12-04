import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location("release_load", Path(__file__).with_name("release-load.py"))
release_load = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release_load)


class ReleaseLoadTests(unittest.TestCase):
    def test_explicit_p95_limit_does_not_hide_p99_or_business_failures(self):
        load={'sent':6000,'written_in_window':6000,'transport_errors':{},'outcomes':{'empty':6000},
              'groups':{'miss':{'mismatched':0}},'p95_ms':200,'p99_ms':500}
        for p95,p99,matched in ((200,500,True),(201,500,True),(200,501,True),(200,500,False)):
            value=load|{'p95_ms':p95,'p99_ms':p99,'groups':{'miss':{'mismatched':0 if matched else 1}}}
            with self.subTest(p95=p95,p99=p99,matched=matched),tempfile.TemporaryDirectory() as name:
                directory=Path(name)
                with patch.object(release_load.subprocess,'check_output',return_value=json.dumps(value)):
                    _,checks=release_load.run_load(directory/'sdk-load',directory,'resolve-miss',{},20,[],500,max_p95=200)
                self.assertEqual(checks['component_p95'],p95<=200)
                self.assertEqual(checks['component_p99'],p99<=500)
                self.assertEqual(checks['expected_outcomes'],matched)

    def test_invalid_latency_limits_are_rejected_before_sandbox_access(self):
        for flag,value in (('--max-p95-ms','nan'),('--max-p95-ms','inf'),('--max-p95-ms','0'),
                           ('--max-p99-ms','nan'),('--max-p99-ms','inf')):
            command=[sys.executable,str(Path(__file__).with_name('release-load.py')),'resolve',
                     '--mariadb-container','unused','--report','/tmp/unused-latency-validation.json',flag,value]
            result=subprocess.run(command,capture_output=True,text=True)
            with self.subTest(flag=flag,value=value):self.assertEqual(result.returncode,2,result.stderr)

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
