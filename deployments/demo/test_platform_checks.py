"""Run integration checks with OPENADS_CHECKS_DOCKER=1 against local Compose."""
import csv
import io
import os
import subprocess
import unittest

from platform_checks import DC, ROOT, query


class Inputs(unittest.TestCase):
    def test_explicit_scope(self):
        for tenant in ('', 'f'*31, 'x'*32, '0'*32+"'", 'A'*32):
            with self.assertRaises(ValueError):
                query(13, tenant)
        with self.assertRaises(ValueError):
            query(14, '0'*32)


@unittest.skipUnless(os.getenv('OPENADS_CHECKS_DOCKER') == '1', 'requires local Compose')
class LocalStores(unittest.TestCase):
    def test_absent_tenant(self):
        tenant = 'f'*32
        for task in (8,9,10,13):
            self.assertEqual(query(task,tenant), [])
        self.assertEqual(query(11,tenant)[0]['clicks'], '0')
        self.assertEqual(query(12,tenant)[0]['consistent'], '0')

    def test_event_reconciliation(self):
        # No application tables or writes. Two USD differences cancel in aggregate.
        sql = (ROOT / 'p13.sql').read_text()
        for table, name in [('ssp_db.publisher_payable_ledger','payable_rows'),
                            ('dsp_db.advertiser_spend_ledger','spend_rows'),
                            ('ssp_db.ssp_delivery_event','events_fixture'),
                            ('dsp_db.dsp_delivery_event','events_fixture')]:
            sql = sql.replace(table,name)
        fixture = """
SET @tenant=1;
START TRANSACTION READ ONLY;
WITH events_fixture AS (
 SELECT 1 tenant_id,1 event_id,101 source_event_key UNION ALL SELECT 1,2,102
 UNION ALL SELECT 1,3,103 UNION ALL SELECT 2,4,104
), payable_rows AS (
 SELECT 1 tenant_id,1 source_event_id,'USD' currency,10 amount_micros
 UNION ALL SELECT 1,2,'USD',20 UNION ALL SELECT 1,3,'EUR',30
 UNION ALL SELECT 1,3,'EUR',-5 UNION ALL SELECT 1,4,'GBP',11
 UNION ALL SELECT 2,4,'USD',100
), spend_rows AS (
 SELECT 1 tenant_id,1 source_event_id,'USD' currency,20 amount_micros
 UNION ALL SELECT 1,2,'USD',10 UNION ALL SELECT 1,3,'JPY',25
),
"""
        sql = sql.replace('WITH entries AS',fixture+' entries AS')
        self.assertNotIn('_db.',sql)
        output = subprocess.check_output(DC + ['exec','-T','mariadb','sh','-c',
            'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -B'],input=sql+'\nCOMMIT;',text=True)
        rows = {r['currency']:r for r in csv.DictReader(io.StringIO(output),delimiter='\t')}
        self.assertEqual(rows['USD']['delta_micros'],'0')
        self.assertEqual(rows['USD']['unequal_events'],'2')
        self.assertEqual(rows['EUR']['missing_spend'],'1')
        self.assertEqual(rows['EUR']['payable_micros'],'25')
        self.assertEqual(rows['JPY']['missing_payable'],'1')
        self.assertEqual(rows['GBP']['orphan_entries'],'1')
