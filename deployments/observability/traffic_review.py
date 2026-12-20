"""Single-operator review of local SSP traffic signals. No serving or billing writes."""
import argparse
import datetime as dt
import fcntl
import hashlib
import http.client
import json
import math
import os
from pathlib import Path
import pwd
import re
import stat
import sys
from urllib.parse import urlencode

DEFAULT = Path(__file__).resolve().parents[2] / 'tmp/traffic-review/events.jsonl'
SCORE = 'open_ads:ssp_review_score:5m'
POINTS = 'open_ads:ssp_review_points:5m'
COMPLETE = 'open_ads:ssp_quality_complete:bool'
COUNTERS = {
    'open_ads:ssp_impression_attempts:increase5m': 'attempts',
    'open_ads:ssp_rejected:increase5m': 'rejected',
    'open_ads:ssp_duplicate_clicks:increase5m': 'duplicate_clicks',
    'open_ads:ssp_click_attempts:increase5m': 'clicks',
}
REASONS = ('click_replay', 'impression_rejection')
ACTIONS = {
    'start': (('open',), 'reviewing'),
    'dismiss': (('reviewing',), 'dismissed'),
    'escalate': (('reviewing',), 'escalated'),
    'resolve': (('escalated',), 'resolved'),
    'reopen': (('dismissed', 'resolved'), 'open'),
}
CODES = ('client_retry', 'integration_error', 'unexpected_traffic', 'insufficient_evidence',
         'monitoring_error', 'follow_up', 'corrected')


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':'), allow_nan=False).encode()


def digest(value):
    return hashlib.sha256(canonical(value)).hexdigest()


def utc(timestamp):
    return dt.datetime.fromtimestamp(timestamp, dt.timezone.utc).isoformat(timespec='milliseconds')


def fetch(minutes):
    # An instant range selector preserves actual evaluation timestamps and gaps.
    names = '|'.join([SCORE, POINTS, COMPLETE, *COUNTERS])
    selector = f'{{job="open-ads-ssp",__name__=~"{names}"}}[{minutes}m]'
    conn = http.client.HTTPConnection('127.0.0.1', 9090, timeout=5)
    try:
        conn.request('GET', '/api/v1/query?' + urlencode({'query': selector}))
        response = conn.getresponse()
        if response.status != 200:
            raise ValueError(f'Prometheus HTTP {response.status}')
        body = response.read(8_388_609)
        if len(body) > 8_388_608:
            raise ValueError('response too large, shorten the time range')
        payload = json.loads(body)
        if payload['status'] != 'success' or payload.get('warnings') or payload['data']['resultType'] != 'matrix':
            raise ValueError('incomplete Prometheus response')
        return payload['data']['result']
    finally:
        conn.close()


def windows(series, *, scored=None):
    samples = {}
    for row in series:
        labels = row['metric']
        instance, name = labels['instance'], labels['__name__']
        if (labels['job'] != 'open-ads-ssp' or not re.fullmatch(r'[a-zA-Z0-9.:_\[\]-]{1,255}', instance)
                or name not in (SCORE, POINTS, COMPLETE, *COUNTERS)):
            raise ValueError('unexpected series')
        key = labels['reason'] if name == POINTS else name
        if name in COUNTERS:
            key = COUNTERS[name]
            if key in ('attempts', 'rejected'):
                if labels.get('source') not in ('sdk', 'supply'):
                    raise ValueError('unexpected impression source')
                key = labels['source'] + '_' + key
        if name == POINTS and key not in REASONS:
            raise ValueError('unexpected reason')
        for timestamp, value in row['values']:
            sample = samples.setdefault((instance, timestamp), {})
            if key in sample:
                raise ValueError('ambiguous series')
            sample[key] = float(value)
    if not samples:
        raise ValueError('no observations, check Prometheus targets and rules')
    counts = dict(incomplete=0, insufficient=0, clear=0, flagged=0)
    cases = []
    for (instance, end), sample in sorted(samples.items()):
        if sample.get(COMPLETE) != 1:
            counts['incomplete'] += 1
            continue
        if SCORE not in sample:
            counts['insufficient'] += 1
            continue
        if any(sample.get(k) not in (0, 50) for k in REASONS) or sum(sample[k] for k in REASONS) != sample[SCORE]:
            raise ValueError('score and reason mismatch')
        if scored is not None:
            scored.append(dict(instance=instance, start=utc(end-300), end=utc(end), score=int(sample[SCORE])))
        if not sample[SCORE]:
            counts['clear'] += 1
            continue
        totals = {key: sample[key] for key in ('sdk_attempts', 'sdk_rejected', 'supply_attempts',
                  'supply_rejected', 'clicks', 'duplicate_clicks')}
        if any(not math.isfinite(n) or n < 0 for n in totals.values()):
            raise ValueError('invalid evidence')
        for total, part in [('sdk_attempts','sdk_rejected'), ('supply_attempts','supply_rejected'),
                            ('clicks','duplicate_clicks')]:
            if totals[part] > totals[total]:
                raise ValueError('invalid denominator')
        counts['flagged'] += 1
        cases.append(dict(instance=instance, start=utc(end-300), end=utc(end),
                          score=int(sample[SCORE]), counts=totals, reasons=[k for k in REASONS if sample[k]]))
    return counts, cases


def case_id(case):
    return digest(['open-ads-ssp', case['instance'], case['end']])[:24]


class Journal:
    def __init__(self, stream):
        self.stream = stream
        self.events = []
        self.cases = {}
        self.head = '0'*64
        for line in stream:
            event = json.loads(line)
            if (not line.endswith(b'\n') or event['previous'] != self.head
                    or event['hash'] != digest({k:v for k,v in event.items() if k != 'hash'})):
                raise ValueError('audit chain mismatch')
            self.apply(event)

    def apply(self, event):
        key, action = event['case_id'], event['action']
        if action == 'capture':
            if key in self.cases or case_id(event['evidence']) != key:
                raise ValueError('inconsistent case ID')
            self.cases[key] = dict(event['evidence'], state='open', case_id=key)
        else:
            allowed, state = ACTIONS[action]
            if key not in self.cases or self.cases[key]['state'] not in allowed:
                raise ValueError('unknown case or invalid transition')
            self.cases[key]['state'] = state
        self.head = event['hash']
        self.events.append(event)

    def append(self, key, action, **fields):
        event = dict(case_id=key, action=action, previous=self.head, actor=pwd.getpwuid(os.geteuid()).pw_name,
                     at=dt.datetime.now(dt.timezone.utc).isoformat(), **fields)
        event['hash'] = digest(event)
        self.apply(event)
        self.stream.write(canonical(event)+b'\n')
        self.stream.flush()
        os.fsync(self.stream.fileno())
        return event

    def capture(self, cases):
        new = []
        for case in cases:
            key = case_id(case)
            if key in self.cases:
                if any(self.cases[key][k] != v for k,v in case.items()):
                    raise ValueError('existing evidence differs')
            else:
                new.append((key, case))
        if len({key for key, _ in new}) != len(new):
            raise ValueError('duplicate window')
        for key, case in new:
            self.append(key, 'capture', evidence=case)
        return len(new)

    def transition(self, key, action, reason):
        if action not in ACTIONS or reason not in CODES:
            raise ValueError('invalid action or reason')
        return self.append(key, action, reason=reason)


def open_journal(path):
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    parent = path.parent.lstat()
    if not stat.S_ISDIR(parent.st_mode) or parent.st_uid != os.geteuid() or parent.st_mode & 0o077:
        raise ValueError('use a private directory owned by the current operator (0700)')
    fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_APPEND | os.O_NOFOLLOW | os.O_NONBLOCK, 0o600)
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.geteuid() or info.st_mode & 0o077 or info.st_nlink != 1:
            raise ValueError('expected private regular journal (0600)')
        fcntl.flock(fd, fcntl.LOCK_EX)
        return os.fdopen(fd, 'r+b')
    except BaseException:
        os.close(fd)
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--journal', type=Path, default=DEFAULT)
    sub = parser.add_subparsers(dest='command', required=True)
    sync = sub.add_parser('sync')
    sync.add_argument('--minutes', type=int, choices=(5, 15, 30, 60, 1440), default=30)
    sub.add_parser('list')
    sub.add_parser('verify').add_argument('--checkpoint', help='previously retained head hash')
    sub.add_parser('history').add_argument('case_id')
    change = sub.add_parser('review')
    change.add_argument('case_id')
    change.add_argument('action', choices=ACTIONS)
    change.add_argument('reason', choices=CODES)
    args = parser.parse_args()
    if args.command == 'sync':
        counts, cases = windows(fetch(args.minutes))
    with open_journal(args.journal) as stream:
        journal = Journal(stream)
        if args.command == 'sync':
            result = dict(counts, created=journal.capture(cases))
        elif args.command == 'list':
            result = sorted(journal.cases.values(), key=lambda c:(c['score'], c['end']), reverse=True)
        elif args.command == 'verify':
            if args.checkpoint and not any(e['hash'] == args.checkpoint for e in journal.events):
                raise ValueError('checkpoint absent from audit history')
            result = dict(events=len(journal.events), cases=len(journal.cases), head=journal.head)
        elif args.command == 'history':
            if args.case_id not in journal.cases:
                raise ValueError('unknown case')
            result = [e for e in journal.events if e['case_id']==args.case_id]
        else:
            result = journal.transition(args.case_id, args.action, args.reason)
    print(json.dumps(result, indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError, http.client.HTTPException) as exc:
        sys.exit(f'review failed: {exc}')
