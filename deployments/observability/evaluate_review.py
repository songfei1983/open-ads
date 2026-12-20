"""Export non-overlapping SSP score windows for blind labeling and evaluate them."""
import argparse
import csv
import datetime as dt
import json
import sys
from pathlib import Path

from traffic_review import case_id, fetch, windows


def cohort(series):
    rows = []
    counts, _ = windows(series, scored=rows)
    # The selection rule must not depend on the score or human verdict.
    last = {}
    selected = []
    for row in rows:
        instance = row['instance']
        start = dt.datetime.fromisoformat(row['start'])
        if instance in last and start < last[instance]:
            continue
        last[instance] = dt.datetime.fromisoformat(row['end'])
        selected.append(dict(id=case_id(row), **row))
    return dict(counts=counts, selected=selected)


def ratio(n, d):
    return n / d if d else None


def evaluate(data, stream):
    reader = csv.DictReader(stream)
    if reader.fieldnames != ['id', 'instance', 'start', 'end', 'label']:
        raise ValueError('unexpected label schema')
    expected = {}
    for sample in data['selected']:
        key = sample['id']
        if key in expected or key != case_id(sample) or sample['score'] not in (0, 50, 100):
            raise ValueError('invalid cohort')
        expected[key] = sample
    labels = []
    for row in reader:
        sample = expected.pop(row['id'], None)
        if (sample is None or None in row or row['label'] not in ('normal','anomaly','unknown','')
                or any(row[key] != sample[key] for key in ('instance','start','end'))):
            raise ValueError('invalid, duplicate or mismatched label')
        if row['label'] in ('normal','anomaly'):
            labels.append((sample['score'], row['label'] == 'anomaly'))
    if expected:
        raise ValueError('incomplete label file, mark uncertain labels unknown')
    result = dict(scored_windows=len(data['selected']), labeled=len(labels),
                  unknown=len(data['selected'])-len(labels), thresholds={})
    for threshold in (50, 100):
        tp = sum(positive and score >= threshold for score, positive in labels)
        fp = sum(not positive and score >= threshold for score, positive in labels)
        tn = sum(not positive and score < threshold for score, positive in labels)
        fn = sum(positive and score < threshold for score, positive in labels)
        result['thresholds'][str(threshold)] = dict(tp=tp, fp=fp, tn=tn, fn=fn,
            false_positive_rate=ratio(fp,fp+tn), precision=ratio(tp,tp+fp), recall=ratio(tp,tp+fn))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='command', required=True)
    export = sub.add_parser('export')
    export.add_argument('directory', type=Path)
    export.add_argument('--minutes', type=int, choices=(30,60,1440), default=60)
    check = sub.add_parser('evaluate')
    check.add_argument('directory', type=Path)
    args = parser.parse_args()
    path = args.directory
    if args.command == 'export':
        data = cohort(fetch(args.minutes))
        path.mkdir(mode=0o700, exist_ok=False)
        (path/'scores.json').write_text(json.dumps(data,indent=2))
        with (path/'labels.csv').open('w', newline='') as stream:
            writer = csv.writer(stream)
            writer.writerow(['id','instance','start','end','label'])
            for s in data['selected']:
                writer.writerow([s['id'],s['instance'],s['start'],s['end'],''])
        print(json.dumps(dict(**data['counts'],selected=len(data['selected']))))
    else:
        with (path/'labels.csv').open(newline='') as stream:
            print(json.dumps(evaluate(json.loads((path/'scores.json').read_text()),stream), indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError) as exc:
        sys.exit(f'evaluation failed: {exc}')
