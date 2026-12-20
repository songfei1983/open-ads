import io
from pathlib import Path
import subprocess
import unittest

import baseline

HERE = Path(__file__).resolve().parent


class Baseline(unittest.TestCase):
    def setUp(self):
        with (HERE / "synthetic.tsv").open() as stream:
            self.groups = baseline.read(stream)

    def test_no_test_leakage(self):
        raw, report = baseline.build(self.groups, True, "1"*32)
        self.assertEqual(report["metrics"]["ctr"]["logistic"]["cold"]["n"], 5000)
        self.groups["ctr", "test"]["0"*32] = (100, 100)
        self.assertEqual(raw, baseline.build(self.groups, True, "1"*32)[0])

    def test_insufficient(self):
        with self.assertRaises(ValueError):
            baseline.fit({"a": (100, 0)})
        self.groups["cvr", "test"].clear()
        with self.assertRaises(ValueError):
            baseline.build(self.groups, True, "1"*32)

    def test_duplicate(self):
        data = (HERE / "synthetic.tsv").read_text()
        with self.assertRaises(ValueError):
            baseline.read(io.StringIO(data + data.splitlines()[1]))

    def test_tied_scores(self):
        result = baseline.metrics([(0.5, (3, 1)), (0.5, (1, 1))])
        self.assertEqual(result["average_precision"], 0.5)
        self.assertEqual(result["ece"], 0)
        self.assertIsNone(baseline.metrics([(0.5, (3, 0))])["average_precision"])


class Database(unittest.TestCase):
    def test_windows(self):
        # Inline derived tables only. No changes to application data or schemas.
        sql = (HERE / "samples.sql").read_text()
        for table in ["advertiser_spend_ledger", "dsp_delivery_event", "ssp_delivery_event",
                      "ssp_click", "dsp_conversion"]:
            sql = sql.replace(("ssp_db." if table.startswith("ssp") else "dsp_db.") + table, table)
        sql = sql.replace("WITH exposures", (HERE / "fixture.sql").read_text() + " exposures")
        result = subprocess.check_output([
            "docker", "exec", "-i", "open-ads-mariadb", "sh", "-c",
            'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -B'], input=sql, text=True)
        groups = baseline.read(io.StringIO(result))
        self.assertEqual({k: list(v.values()) for k, v in groups.items()}, {
            ("ctr", "train"): [(4, 3)], ("cvr", "train"): [(2, 1)],
            ("ctr", "test"): [(2, 1)], ("cvr", "test"): [(1, 0)]})
