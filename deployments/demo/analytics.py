"""Incremental aggregate mirror for the single-tenant local Compose sandbox."""
import argparse
from collections import defaultdict
import csv
from datetime import datetime, timedelta, timezone
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import urllib.error
import urllib.request

HERE = Path(__file__).resolve().parent
DC = ['docker', 'compose', '-f', str(HERE.parent / 'docker-compose.yml')]
TENANT = '0' * 31 + '1'
OUTPUT = HERE.parents[1] / 'console/web/local-performance.json'
KEY = ('kind', 'advertiser', 'campaign', 'currency', 'day')
COUNTS = ('impressions', 'clicks', 'mature', 'converted', 'purchases',
          'spend_micros', 'net_revenue_micros')
COLUMNS = 'advertiser,campaign,currency,customer_key,order_key,purchased_at,gross_micros,refund_micros,cost_micros'.split(',')


def direct():
    """The batch container reaches Compose services over the network, not Docker."""
    return os.environ.get('OPENADS_ANALYTICS_DIRECT') == '1'


def cohorts(stream, now):
    """Complete order history, one final state per order. Never export customer keys."""
    reader = csv.DictReader(stream)
    if reader.fieldnames != COLUMNS:
        raise ValueError('Unexpected order columns')
    seen = {}
    customers = defaultdict(list)
    for row in reader:
        if None in row or None in row.values():
            raise ValueError(f'Incomplete order at line {reader.line_num}')
        adv, campaign, currency, customer, order, timestamp, *amounts = (row[k] for k in COLUMNS)
        if (not all(re.fullmatch('[a-f0-9]{32}', v) for v in (adv, campaign))
                or not all(re.fullmatch('[a-f0-9]{64}', v) for v in (customer, order))
                or not re.fullmatch('[A-Z]{3}', currency)
                or not all(re.fullmatch('[0-9]{1,18}', v) for v in amounts)):
            raise ValueError(f'Invalid order at line {reader.line_num}')
        at = datetime.fromisoformat(timestamp.replace('Z', '+00:00'))
        gross, refund, cost = map(int, amounts)
        if at.tzinfo is None or at > now or gross <= 0 or refund > gross:
            raise ValueError(f'Invalid date or amount at line {reader.line_num}')
        key = adv, order
        if key in seen:
            if seen[key] != row:
                raise ValueError(f'Conflicting order at line {reader.line_num}')
            continue
        seen[key] = row
        customers[adv, currency, customer].append((at.astimezone(timezone.utc), order, campaign, gross-refund-cost))
    groups = defaultdict(lambda: dict(customers=0, mature_customers=0, contribution_micros=0))
    for (adv, currency, _), orders in customers.items():
        first, _, campaign, _ = min(orders)
        group = groups[adv, campaign, currency, first.date().isoformat()]
        group['customers'] += 1
        end = first + timedelta(days=90)
        if now >= end:
            group['mature_customers'] += 1
            group['contribution_micros'] += sum(value for at, _, _, value in orders if at < end)
    return [dict(kind='cohort', advertiser=a, campaign=c, currency=u, day=d, **v)
            for (a, c, u, d), v in groups.items()]


def demo_orders():
    """Ten mature synthetic customers, each with a repeat purchase."""
    stream = io.StringIO()
    writer = csv.writer(stream)
    writer.writerow(COLUMNS)
    for n in range(10):
        customer = hashlib.sha256(f'demo-customer-{n}'.encode()).hexdigest()
        for action, month, gross, refund in [('first', 1, 20000000, 0), ('repeat', 2, 12000000, 2000000)]:
            order = hashlib.sha256(f'demo-{action}-{n}'.encode()).hexdigest()
            writer.writerow(['de' + '0' * 30, 'de' + '0' * 29 + '1', 'USD', customer, order,
                             f'2025-{month:02d}-{n+1:02d}T00:00:00Z', gross, refund, 5000000])
    stream.seek(0)
    return stream


def daily():
    query = 'SET @daily=1;\n' + (HERE / 'performance.sql').read_text()
    if direct():
        env = os.environ.copy()
        env['MYSQL_PWD'] = os.environ.get('MARIADB_PASSWORD', '')
        result = subprocess.check_output(
            ['mariadb', '--protocol=TCP', '-h', os.environ.get('MARIADB_HOST', 'mariadb'),
             '-P', os.environ.get('MARIADB_PORT', '3306'),
             '-u', os.environ.get('MARIADB_USER', 'root'), '--batch', '--skip-ssl'],
            input=query, text=True, env=env)
        return [dict(kind='delivery', advertiser=r['advertiser'], campaign=r['campaign'],
                     currency=r['currency'], day=r['impression_day'], **{k: int(r[k]) for k in COUNTS})
                for r in csv.DictReader(io.StringIO(result), delimiter='\t') if r['tenant'] == TENANT]
    result = subprocess.check_output(DC + ['exec', '-T', 'mariadb', 'sh', '-c',
        'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -B'], input=query, text=True)
    return [dict(kind='delivery', advertiser=r['advertiser'], campaign=r['campaign'],
                 currency=r['currency'], day=r['impression_day'], **{k: int(r[k]) for k in COUNTS})
            for r in csv.DictReader(io.StringIO(result), delimiter='\t') if r['tenant'] == TENANT]


def ch(query, data=''):
    if direct():
        request = urllib.request.Request(
            os.environ.get('CLICKHOUSE_HTTP_URL', 'http://clickhouse:8123'),
            data=(query + ('\n' + data if data else '')).encode('utf-8'),
            headers={
                'X-ClickHouse-User': os.environ.get('CLICKHOUSE_USER', 'dmp_user'),
                'X-ClickHouse-Key': os.environ.get('CLICKHOUSE_PASSWORD', ''),
            },
            method='POST')
        try:
            with urllib.request.urlopen(request, timeout=120) as response:
                return response.read().decode('utf-8')
        except urllib.error.HTTPError as error:
            raise RuntimeError(error.read().decode('utf-8', 'replace')) from error
    return subprocess.check_output(DC + ['exec', '-T', 'clickhouse', 'sh', '-c',
        'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --query "$1"',
        'sh', query], input=data, text=True)


def current():
    query = 'SELECT payload FROM ads_local.daily FINAL WHERE deleted=0 FORMAT JSONEachRow'
    return [json.loads(json.loads(line)['payload']) for line in ch(query).splitlines()]


def keyed(rows):
    return {tuple(row[field] for field in KEY): row for row in rows}


def sync(rows, kinds):
    ch('CREATE DATABASE IF NOT EXISTS ads_local')
    ch('''CREATE TABLE IF NOT EXISTS ads_local.daily
          (kind String, advertiser String, campaign String, currency String, day Date,
           revision UInt64, deleted UInt8, payload String)
          ENGINE=ReplacingMergeTree(revision) ORDER BY (kind, advertiser, campaign, currency, day)''')
    previous = keyed(current())
    target = {k: v for k, v in previous.items() if k[0] not in kinds}
    target.update(keyed(rows))
    version = int(ch('SELECT max(revision) FROM ads_local.daily')) + 1
    batch = []
    for key in target.keys() | previous.keys():
        if previous.get(key) != target.get(key):
            batch.append(json.dumps(dict(zip(KEY, key), revision=version,
                deleted=int(key not in target), payload=json.dumps(target.get(key)))))
    if batch:
        ch('INSERT INTO ads_local.daily FORMAT JSONEachRow', '\n'.join(batch) + '\n')
    verified = keyed(current())
    if verified != target:
        raise RuntimeError('ClickHouse reconciliation failed')
    return [verified[k] for k in sorted(verified)], len(batch)


def write_snapshot(report, path):
    # Publish only complete snapshots. The local Console joins the reader group.
    out = tempfile.NamedTemporaryFile(dir=path.parent, delete=False, mode='w', encoding='utf-8')
    tmp = Path(out.name)
    try:
        with out:
            json.dump(report, out, sort_keys=True)
            out.flush()
            os.fchmod(out.fileno(), 0o640)
            # In the batch container root replaces the bind-mounted snapshot.
            # Give it the same reader group as the Console so 0640 stays private.
            if os.geteuid() == 0 and os.environ.get('OPENADS_SNAPSHOT_GID'):
                os.fchown(out.fileno(), -1, int(os.environ['OPENADS_SNAPSHOT_GID']))
        tmp.replace(path)
    finally:
        tmp.unlink(missing_ok=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--orders', type=Path, help='Complete local synthetic order export for one tenant')
    args = parser.parse_args()
    with Path(__file__).open() as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        now = datetime.now(timezone.utc)
        rows = daily()
        kinds = {'delivery'}
        if args.orders:
            with args.orders.open(encoding='utf-8') as stream:
                rows.extend(cohorts(stream, now))
            kinds.add('cohort')
        samples = cohorts(demo_orders(), now)
        for sample in samples:
            sample['kind'] = 'example'
        rows.extend(samples)
        kinds.add('example')
        verified, changed = sync(rows, kinds)
        # Do not present a previously imported cohort as fresh without its source.
        report = dict(as_of=now.isoformat(), rows=[r for r in verified if r['kind'] in kinds])
        write_snapshot(report, OUTPUT)
        print(f'ClickHouse changed {changed} rows. http://127.0.0.1:8083/performance.html')


if __name__ == '__main__':
    main()
