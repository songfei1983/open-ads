import io
import json
from pathlib import Path
import tempfile
import unittest
from datetime import datetime, timezone
from analytics import cohorts, demo_orders, sync, write_snapshot
import os
import uuid

NOW = datetime(2026, 12, 14, tzinfo=timezone.utc)


class Snapshot(unittest.TestCase):
    def test_private_atomic_replacement(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / 'local-performance.json'
            path.write_text('old')
            report = {'rows': [{'clicks': 2}]}
            write_snapshot(report, path)
            self.assertEqual(path.stat().st_mode & 0o777, 0o640)
            with self.assertRaises(TypeError):
                write_snapshot({'rows': [object()]}, path)
            self.assertEqual(json.loads(path.read_text()), report)
            self.assertEqual(list(path.parent.iterdir()), [path])


class Cohorts(unittest.TestCase):
    def test_sample(self):
        groups = cohorts(demo_orders(), NOW)
        self.assertEqual(sum(g['mature_customers'] for g in groups), 10)
        self.assertEqual(sum(g['contribution_micros'] for g in groups), 200000000)
        self.assertNotIn('customer_key', str(groups))
        self.assertNotIn('order_key', str(groups))

    def test_window_replay_currency(self):
        header, first, repeat = demo_orders().getvalue().splitlines()[:3]
        boundary = repeat.replace('2025-02-01', '2025-04-01')
        euro = repeat.replace('USD', 'EUR').replace(repeat.split(',')[4], 'a'*64)
        stream = io.StringIO('\n'.join([header, boundary, first, first, euro]))
        rows = cohorts(stream, datetime(2025, 4, 1, tzinfo=timezone.utc))
        usd, eur = sorted(rows, key=lambda r: r['currency'], reverse=True)
        self.assertEqual(usd['contribution_micros'], 15000000)
        self.assertEqual(usd['customers'], 1)
        self.assertEqual(eur['mature_customers'], 0)
        self.assertEqual(eur['contribution_micros'], 0)

    def test_conflicting_order(self):
        header, first = demo_orders().getvalue().splitlines()[:2]
        with self.assertRaises(ValueError):
            cohorts(io.StringIO('\n'.join([header, first, first.replace('USD', 'EUR')])), NOW)


@unittest.skipUnless(os.environ.get('OPENADS_TEST_CLICKHOUSE') == '1', 'requires local ClickHouse')
class Mirror(unittest.TestCase):
    def test_changes_and_removals(self):
        kind = 'test_' + uuid.uuid4().hex
        sample = dict(cohorts(demo_orders(), NOW)[0], kind=kind)
        try:
            for value, expected in [(1, 1), (1, 0), (2, 1)]:
                sample['contribution_micros'] = value
                rows, count = sync([sample], {kind})
                self.assertEqual(count, expected)
                self.assertEqual([r for r in rows if r['kind'] == kind], [sample])
        finally:
            rows, count = sync([], {kind})
        self.assertEqual(count, 1)
        self.assertFalse(any(r['kind'] == kind for r in rows))


if __name__ == '__main__':
    unittest.main()
