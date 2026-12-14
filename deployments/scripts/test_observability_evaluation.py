import csv
import io
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

from test_observability_review import fixture

with patch.object(sys, 'path', [str(Path(__file__).resolve().parents[1]/'observability'), *sys.path]):
    from evaluate_review import cohort, evaluate


def dataset():
    series = []
    for inst, score in enumerate([100, 50, 0, 50, 0, 100]):
        rows = fixture(f'ssp-{inst}')
        rows[1]['values'][0][1] = str(score)
        rows[2]['values'][0][1] = str(min(50, score))
        rows[3]['values'][0][1] = str(max(0, score-50))
        series.extend(rows)
    return cohort(series)


def labels(data, values):
    stream = io.StringIO()
    writer = csv.writer(stream)
    writer.writerow(['id','instance','start','end','label'])
    for row, label in zip(data['selected'], values):
        writer.writerow([row[k] for k in ('id','instance','start','end')]+[label])
    stream.seek(0)
    return stream


class Evaluation(unittest.TestCase):
    def test_confusion_matrix_and_abstention(self):
        data = dataset()
        stream = labels(data,['anomaly','normal','normal','anomaly','anomaly','unknown'])
        result = evaluate(data,stream)
        self.assertEqual(result['unknown'],1)
        low, high = (result['thresholds'][k] for k in ('50','100'))
        self.assertEqual((low['tp'],low['fp'],low['tn'],low['fn']),(2,1,1,1))
        self.assertEqual(low['false_positive_rate'],0.5)
        self.assertEqual(low['recall'],2/3)
        self.assertEqual(high['precision'],1)
        self.assertEqual(high['false_positive_rate'],0)
        self.assertEqual(high['recall'],1/3)

    def test_no_negatives_and_no_samples(self):
        for data in [dataset(), cohort(fixture()[:1])]:
            result = evaluate(data, labels(data,['anomaly']*6))
            self.assertIsNone(result['thresholds']['50']['false_positive_rate'])

    def test_no_overlapping_windows(self):
        series = fixture()
        for row in series:
            end, value = row['values'][0]
            row['values'] = [[end + seconds, value] for seconds in (0,60,240,300)]
        data = cohort(series)
        self.assertEqual(len(data['selected']),2)
        self.assertEqual(data['selected'][0]['end'],data['selected'][1]['start'])

    def test_malformed_or_duplicated_labels(self):
        data = dataset()
        for values in [['normal'],['bad']*6]:
            with self.assertRaises(ValueError):
                evaluate(data,labels(data,values))
        text = labels(data,['normal']*6).getvalue()
        with self.assertRaises(ValueError):
            evaluate(data,io.StringIO(text+text.splitlines()[-1]))
