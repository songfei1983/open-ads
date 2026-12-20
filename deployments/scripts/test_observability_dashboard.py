import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

module = Path(__file__).resolve().parents[1] / 'observability' / 'dashboard.py'
spec = importlib.util.spec_from_file_location('dashboard', module)
dashboard = importlib.util.module_from_spec(spec)
spec.loader.exec_module(dashboard)


class DashboardTest(unittest.TestCase):
    def test_shared_rate_comes_from_each_window(self):
        with tempfile.TemporaryDirectory() as folder:
            p = Path(folder) / 'capacity-report.json'
            raw = dict(phase='measuring', duration_seconds=1800, warmup=dict(target_qps=100))
            p.write_text(json.dumps(raw))
            self.assertEqual(dashboard.capacity(p)['qps'], 100)
            raw.update(load=dict(target_qps=300))
            p.write_text(json.dumps(raw))
            self.assertEqual(dashboard.capacity(p)['qps'], 300)

    def test_archive_matches_traces(self):
        data = dashboard.payload([])
        self.assertEqual(len(data['components']), 12)
        self.assertEqual(len(data['runs']), 4)
        for run in data['runs']:
            self.assertEqual(run['pending_max'], max(s['pending'] for s in run['samples']))
            self.assertEqual(len(run['minutes']), 10)
            self.assertEqual(run['accepted'], run['ledger']['spend_count'])
        self.assertNotIn(b'/*DATA*/', dashboard.page([], False))

    def test_component_report_is_filtered(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root)/'report.json'
            path.write_text(json.dumps({'scenarios':{'sdk':{'passed':True, 'private':'secret'},
                                                        'untrusted':{'passed':True}}}))
            d = dashboard.payload([],path)
            self.assertEqual(list(d['components']),['sdk'])
            self.assertNotIn('private',d['components']['sdk'])
            self.assertFalse(d['componentPassed'])

    def test_private_report_filter_and_growing_file(self):
        with tempfile.TemporaryDirectory() as root:
            p = Path(root)/'capacity-report.json'
            self.assertEqual(dashboard.payload([p])['runs'][-1]['phase'], 'unavailable')
            raw = {'phase':'measuring', 'duration_seconds':600, 'diagnostic_before':'secret-test',
                   'metrics_before':{'ssp':{'open_ads_ssp_notices_failed_total':3}},
                   'samples':[{'elapsed_seconds':10, 'containers':{}, 'database':{'pending':8,'oldest_pending_seconds':1},
                               'metrics':{'ssp':{'open_ads_ssp_notices_failed_total':5,'secret-test':3}}}]}
            p.write_text(json.dumps(raw))
            d = dashboard.capacity(p)
            self.assertEqual(d['samples'][0]['notices'], 2)
            self.assertIsNone(d['notices'])
            self.assertNotIn(b'secret-test',dashboard.page([p],False))
            raw.update(phase='failed',component_error_totals={'ssp':{'open_ads_ssp_notices_failed_total':7}},
                       checks={'all_notices_delivered':False})
            p.write_text(json.dumps(raw))
            self.assertEqual(dashboard.capacity(p)['notices'],7)
            self.assertEqual(dashboard.capacity(p)['failed_checks'],['all_notices_delivered'])

    @patch.object(dashboard.http.client, 'HTTPConnection')
    def test_metrics_allowlist_and_unavailable(self, conn):
        response = conn.return_value.getresponse.return_value
        response.status = 200
        response.read.return_value = b'open_ads_http_requests_total 124\nopen_ads_go_heap_alloc_bytes 123\nprivate 44\n'
        self.assertEqual(dashboard.scrape(8080),{'http_requests_total':124,'go_heap_alloc_bytes':123})
        response.status = 503
        self.assertIsNone(dashboard.scrape(8080))

    @patch.object(dashboard.subprocess, 'check_output')
    def test_docker_filters_other_projects(self, execute):
        execute.return_value = 'open-ads-valkey 0.7% 12MiB / 7GiB\nother 1% 1MiB / 1GiB\n'
        self.assertEqual(dashboard.docker_stats(),{'valkey':'0.7% 12MiB / 7GiB'})
