"""Run the exact report on connection-local MariaDB fixtures, never on live rows."""
from decimal import Decimal
from pathlib import Path
import subprocess
import unittest


class Report(unittest.TestCase):
    def test_attribution(self):
        here = Path(__file__).resolve().parent
        report = (here / "performance.sql").read_text()
        fixture = """
        CREATE TEMPORARY TABLE dsp_db.advertiser_spend_ledger AS
          SELECT 1 tenant_id, seq source_event_id, 2 advertiser_id, 3 campaign_id,
            'USD' currency, 4200 amount_micros FROM seq_1_to_10000;
        CREATE TEMPORARY TABLE dsp_db.dsp_delivery_event (PRIMARY KEY (tenant_id,event_id)) AS
          SELECT 1 tenant_id, seq event_id, seq source_event_key, 2 advertiser_id,
            3 campaign_id, 'USD' currency, 'billable' event_type FROM seq_1_to_10000;
        CREATE TEMPORARY TABLE ssp_db.ssp_delivery_event (PRIMARY KEY (tenant_id,source_event_key)) AS
          SELECT 1 tenant_id, seq source_event_key, TIMESTAMP('2020-01-01') occurred_at, 'impression' event_type FROM seq_1_to_10000;
        CREATE TEMPORARY TABLE ssp_db.ssp_click AS
          SELECT 1 tenant_id, seq impression_key, seq click_ref,
            TIMESTAMP('2020-01-01') clicked_at FROM seq_1_to_200;
        CREATE TEMPORARY TABLE dsp_db.dsp_conversion AS
          SELECT 1 tenant_id, 2 advertiser_id, seq order_key, 1 event_version,
            seq click_ref, 'USD' currency, TIMESTAMP('2020-01-02') purchased_at,
            23000000 gross_micros, 0 refunded_micros FROM seq_1_to_10;
        INSERT INTO dsp_db.dsp_conversion VALUES
          (1,2,1,2,1,'USD','2020-01-02',23000000,20000000),
          (1,2,11,1,1,'USD','2020-01-08',23000000,0),
          (1,2,12,1,1,'EUR','2020-01-02',23000000,0),
          (1,4,13,1,1,'USD','2020-01-02',23000000,0),
          (2,2,14,1,1,'USD','2020-01-02',23000000,0);
        """
        more = """
        INSERT INTO dsp_db.dsp_conversion VALUES
          (1,2,15,1,1,'USD','2020-01-03',1000000,0);
        """
        cmd = ["docker", "compose", "-f", str(here.parent / "docker-compose.yml"),
               "exec", "-T", "mariadb", "sh", "-c",
               'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NB dsp_db']
        result = subprocess.check_output(cmd, input=fixture + report + more + report, text=True)
        first, second = [row.split("\t")[4:] for row in result.splitlines()]
        self.assertEqual(list(map(Decimal, first[:-2])), list(map(Decimal, [
            "10000", "200", "200", "10", "42000000", "210000000",
            "0.02", "0.05", "4.20", "0.21", "4.20", "5"])))
        self.assertEqual(second[:6], ["10000", "200", "200", "11", "42000000", "211000000"])
        self.assertEqual(Decimal(second[7]), Decimal("0.05"))


if __name__ == "__main__":
    unittest.main()
