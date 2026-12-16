import importlib.util
import copy
import json
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

spec=importlib.util.spec_from_file_location("soak_load",Path(__file__).with_name("soak-load.py"))
soak=importlib.util.module_from_spec(spec)
spec.loader.exec_module(soak)


class SoakLoadTests(unittest.TestCase):
    def report(self):
        state={"budget_errors":0,"underflow":0,"pending":0,"quarantined":0,"budget_spent_errors":0,
               "payable_count":0,"payable_micros":0,"spend_count":0,"spend_micros":0}
        final=state|{"payable_count":300,"payable_micros":1260000,"spend_count":300,"spend_micros":1260000}
        return {"load":{"written_in_window":300,"sent":300,"outcomes":{"accepted":300},"transport_errors":{},
                        "billable":{"impression_written":300,"sdk":{"p95_ms":2,"p99_ms":3},
                                    "minutes":[{"outcomes":{"accepted":300},"sdk":{"count":300,"p99_ms":3}}]}},
                "baseline":state,"final":final,"samples":[{"database":state}],"sample_errors":[],
                "metrics_before":{"8080":{"open_ads_ssp_dsp_errors_total":0,"open_ads_ssp_dsp_timeouts_total":0}},
                "metrics_after":{"8080":{"open_ads_ssp_dsp_errors_total":0,"open_ads_ssp_dsp_timeouts_total":0}}}

    def test_financial_and_measurement_failures_cannot_pass(self):
        baseline=self.report()
        self.assertTrue(all(soak.check_result(baseline,300,4200).values()))
        for failure in ("spend","write","duplicate","budget","sample"):
            with self.subTest(failure=failure):
                report=copy.deepcopy(baseline)
                if failure=="spend":report["final"]["spend_count"]-=1
                if failure=="write":report["load"]["written_in_window"]-=1
                if failure=="duplicate":report["load"]["outcomes"]={"accepted":299,"duplicate":1}
                if failure=="budget":report["samples"][0]["database"]["budget_errors"]=1
                if failure=="sample":report["sample_errors"]=[{"error_type":"TimeoutError"}]
                self.assertFalse(all(soak.check_result(report,300,4200).values()))

    def test_budget_comparison_is_one_consistent_snapshot(self):
        class Database:
            def sql(self,query):
                self.query=query
                return '{"budget_errors":0}\n{"budget_spent_errors":0}'
        db=Database()
        soak.database_snapshot(db,{"line_item":"a"*32,"placement":"b"*32},"0"*31+"1",full=True)
        self.assertIn("START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY",db.query)
        self.assertTrue(db.query.endswith("COMMIT"))
        self.assertIn("FORCE INDEX (idx_billable_outbox_observe)", db.query)
        self.assertIn("MIN(o.occurred_at)", db.query)
        self.assertIn("r.outcome='billable'",db.query)
        with self.assertRaises(ValueError):
            soak.database_snapshot(db,{"line_item":"'; DROP TABLE x","placement":"b"*32},"0"*31+"1")

    def test_timeout_stops_owned_load_and_always_writes_failed_report(self):
        for location in ("load","cleanup"):
            with self.subTest(location=location),tempfile.TemporaryDirectory() as directory:
                fixture=Path(directory)/"fixture.json"
                fixture.write_text(json.dumps({"placement":"a"*32,"line_item":"b"*32,"origin":"https://synthetic.test","amount_micros":4200}))
                report_path=Path(directory)/"report.json"
                args=SimpleNamespace(fixture=fixture,mariadb_container="synthetic-db",app_container="synthetic-app",
                    containers=["synthetic-app"],report=report_path,tenant="0"*31+"1",duration=1,warmup=0,sample_interval=1,drain_timeout=0)
                healthy=self.report()
                snapshot=healthy["baseline"]|{"budget_accounts":[{"limit":10**9,"spent":0,"leased":0}]}
                outputs=["synthetic-commit","aarch64","/tmp/openads-soak.synthetic",
                         subprocess.TimeoutExpired("docker",1) if location=="load" else json.dumps(healthy["load"])]
                cleanup=subprocess.TimeoutExpired("docker",1) if location=="cleanup" else subprocess.CompletedProcess([],0)
                observer=Mock();observer.connections={};observer.metrics.return_value=healthy["metrics_before"]["8080"]
                thread=Mock();thread.is_alive.return_value=False
                with (patch.object(soak.argparse.ArgumentParser,"parse_args",return_value=args),
                      patch.object(soak.release,"Sandbox",return_value=observer),
                      patch.object(soak.release,"wait_for_fixture"),patch.object(soak.release,"wait_for_empty_outbox",return_value=0),
                      patch.object(soak,"database_snapshot",return_value=snapshot),
                      patch.object(soak,"stop_remote_load") as stop,
                      patch.object(soak.threading,"Thread",return_value=thread),
                      patch.object(soak.subprocess,"check_output",side_effect=outputs),
                      patch.object(soak.subprocess,"run",side_effect=[subprocess.CompletedProcess([],0),subprocess.CompletedProcess([],0),cleanup])):
                    self.assertEqual(soak.main(),1)
                    stop.assert_called_once_with("synthetic-app","/tmp/openads-soak.synthetic")
                report=json.loads(report_path.read_text())
                self.assertEqual(report["status"],"failed")
                self.assertTrue(report["load_stopped"])
                if location=="load":self.assertIn("partial_final",report)
                else:self.assertEqual(report["cleanup_error_type"],"TimeoutExpired")


if __name__=="__main__":unittest.main()
