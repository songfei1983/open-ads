import concurrent.futures
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

script = Path(__file__).resolve().parents[1] / 'observability' / 'traffic_review.py'
spec = importlib.util.spec_from_file_location('traffic_review', script)
review = importlib.util.module_from_spec(spec)
spec.loader.exec_module(review)


def fixture(instance='ssp:8080'):
    def series(name, value, **labels):
        return dict(metric=dict(__name__=name, instance=instance, job='open-ads-ssp', **labels),
                    values=[[1800000000.25, str(value)]])
    rows = [series(review.COMPLETE, 1), series(review.SCORE, 100)]
    rows.extend(series(review.POINTS, 50, reason=reason) for reason in review.REASONS)
    for name, key in review.COUNTERS.items():
        if key in ('clicks','duplicate_clicks'):
            rows.append(series(name, 100 if key=='clicks' else 40))
        else:
            rows.extend(series(name, 200 if key=='attempts' else 30, source=s) for s in ('sdk','supply'))
    return rows


class TrafficReview(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / 'events.jsonl'
        self.counts, self.cases = review.windows(fixture())
        self.key = review.case_id(self.cases[0])

    def capture(self):
        with review.open_journal(self.path) as stream:
            return review.Journal(stream).capture(self.cases)

    def cli(self, *args, ok=True):
        result = subprocess.run([sys.executable, '-B', str(script), '--journal', str(self.path), *args],
                                text=True, capture_output=True)
        if not ok:
            self.assertNotEqual(result.returncode, 0)
            return
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def test_windows(self):
        self.assertEqual(self.counts['flagged'], 1)
        self.assertEqual(self.cases[0]['counts']['duplicate_clicks'], 40)
        self.assertEqual(len(review.windows(fixture()+fixture('second'))[1]), 2)
        rows = fixture()
        self.assertEqual(review.windows(rows[:1])[0]['insufficient'], 1)
        rows[0]['values'][0][1] = '0'
        self.assertEqual(review.windows(rows)[0]['incomplete'], 1)
        rows = fixture()
        for row in rows[1:4]:
            row['values'][0][1] = '0'
        self.assertEqual(review.windows(rows)[0]['clear'], 1)
        rows[1]['values'][0][1] = '50'
        with self.assertRaises(ValueError):
            review.windows(rows)
        rows[2]['values'][0][1] = '50'
        self.assertEqual(review.windows(rows)[1][0]['reasons'], ['click_replay'])

    def test_inconsistent_series(self):
        for series in [[], fixture()*2, fixture()[:3]]:
            with self.assertRaises(ValueError):
                review.windows(series)

    def test_concurrent_sync(self):
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
            self.assertEqual(sum(pool.map(lambda _: self.capture(), range(16))), 1)
        self.assertEqual(self.cli('verify')['events'], 1)
        self.assertEqual(self.path.stat().st_mode & 0o777, 0o600)

    def test_lifecycle_and_checkpoint(self):
        self.capture()
        initial = self.path.read_bytes()
        self.cli('review', self.key, 'resolve', 'corrected', ok=False)
        self.assertEqual(initial, self.path.read_bytes())
        for action, reason in [('start','follow_up'),('dismiss','client_retry'),('reopen','follow_up'),
                               ('start','follow_up'),('escalate','unexpected_traffic'),('resolve','corrected')]:
            self.cli('review', self.key, action, reason)
        self.assertEqual(self.capture(), 0)
        self.assertEqual(self.cli('list')[0]['state'], 'resolved')
        history = self.cli('history', self.key)
        self.assertEqual(len(history), 7)
        self.cli('verify', '--checkpoint', history[2]['hash'])
        self.path.write_bytes(initial)
        self.cli('verify', '--checkpoint', history[-1]['hash'], ok=False)

    def test_tampering_and_permissions(self):
        self.capture()
        self.path.write_bytes(self.path.read_bytes().replace(b'click_replay', b'changed'))
        self.cli('verify', ok=False)
        self.path.chmod(0o644)
        with self.assertRaises(ValueError):
            review.open_journal(self.path)
