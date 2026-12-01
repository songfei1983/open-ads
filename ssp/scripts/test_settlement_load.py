import gzip
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

spec=importlib.util.spec_from_file_location("settlement_latency",Path(__file__).with_name("settlement-latency.py"))
latency=importlib.util.module_from_spec(spec)
spec.loader.exec_module(latency)


class SettlementLatencyTests(unittest.TestCase):
    def test_collects_only_whitelisted_measurement_fields(self):
        record={"msg":"http request","path":"/rtb/v1/billable/private-id","time":"2026-11-30T00:00:01Z",
                "duration_ms":12,"status":204,"event_token":"private-token","request_id":"private-id"}
        measurement=latency.billable_measurement(json.dumps(record))
        self.assertEqual(measurement,[record["time"],12,204])
        self.assertNotIn("private",json.dumps(measurement))
        record["path"]="/openrtb2/bid"
        self.assertIsNone(latency.billable_measurement(json.dumps(record)))

    def test_window_excludes_preparation_and_keeps_drain_tail(self):
        with tempfile.TemporaryDirectory() as directory:
            path=Path(directory)/"timings.jsonl.gz"
            with gzip.open(path,"wt") as stream:
                for row in [["2026-11-29T23:59:59Z",999,500],["2026-11-30T00:00:01Z",2,204],
                            ["2026-11-30T00:01:01Z",238,204],["2026-11-30T00:02:01Z",999,500]]:
                    stream.write(json.dumps(row)+"\n")
            report={"load":{"window_started_at":"2026-11-30T00:00:00Z","window_ended_at":"2026-11-30T00:01:00Z"},
                    "finished_at":"2026-11-30T00:02:00Z"}
            result=latency.summarize(path,report)
        self.assertEqual(result["count"],2)
        self.assertEqual(result["p99_floor_ms"],238)
        self.assertEqual(result["completed_after_load_window"],1)
        self.assertEqual(result["status_counts"],{204:2})


if __name__=="__main__":unittest.main()
