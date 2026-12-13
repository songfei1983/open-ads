"""Offline PG-03/04 SQL probes, intentionally independent of the HTTP service."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path
import time

from migrate import database, PG, require

BASE = Path(__file__).parent
TENANT = "'00000000-0000-0000-0000-000000000001'"
KEY = f"{TENANT},'synthetic',sha256(int8send(1))"


def wait_for(sql, name, event):
    for _ in range(60):
        if sql(f"SELECT count(*) FROM pg_stat_activity WHERE application_name='{name}' AND wait_event='{event}';") == '1':
            return
        time.sleep(.04)
    raise RuntimeError(f'{name} failed to reach {event}')


def barrier(sql):
    # A durable deny is visible to new transactions before the drain starts.
    # Readers take a shared lock before admission and recheck at READ COMMITTED.
    with ThreadPoolExecutor(max_workers=2) as pool:
        reader = pool.submit(sql, f"""SET application_name='reader';
          BEGIN ISOLATION LEVEL READ COMMITTED;
          SELECT pg_advisory_xact_lock_shared(gate_key({KEY}));
          SELECT admitted({KEY},1);
          SELECT pg_sleep(3);
          SELECT admitted({KEY},1);
          COMMIT;""")
        wait_for(sql, 'reader', 'PgSleep')
        sql(f"INSERT INTO denied VALUES({KEY}) ON CONFLICT DO NOTHING;")
        drain = pool.submit(sql, f"""SET application_name='drain'; BEGIN;
          SELECT pg_advisory_xact_lock(gate_key({KEY})); COMMIT;""")
        wait_for(sql, 'drain', 'advisory')
        require(sql(f"SELECT admitted({KEY},1);") == 'f', 'new admission after deny')
        require(reader.result().split() == ['t', 'f'], 'reader did not recheck')
        drain.result()
    require(sql(f"SELECT * FROM resolve({KEY},1);") == '', 'subject visible after barrier')
    sql("UPDATE readiness SET ready=false,epoch=2;")
    control = KEY.replace('int8send(1)', 'int8send(2)')
    require(sql(f"SELECT admitted({control},2);") == 'f', 'unready admitted')
    sql("UPDATE readiness SET ready=true;")
    require(sql(f"SELECT admitted({control},1),admitted({control},2),admitted({KEY},2);") == 'f\tt\tf',
            'epoch mismatch')


def exercise(sql, n):
    sql((BASE/'audience.sql').read_text())
    # Build a new, unpublished snapshot in bulk instead of maintaining a
    # randomly keyed index during load. Verify the replay as a set.
    bulk = n > 1000000
    if bulk:
        sql("CREATE TABLE staging (LIKE membership INCLUDING CONSTRAINTS);")
    def load():
        for offset in range(0, n, 1000000):
            sql(f"""INSERT INTO {"staging" if bulk else "membership"}
                SELECT {TENANT},'synthetic',1,sha256(int8send(i)),i%100
                FROM generate_series({offset+1}::bigint,{min(offset+1000000,n)}) i
                ON CONFLICT DO NOTHING;""")
    start = time.monotonic()
    load()
    if bulk:
        sql("INSERT INTO membership SELECT * FROM staging ORDER BY tenant,namespace,snapshot,token,segment;")
    seconds = time.monotonic()-start
    if bulk:
        # Primary key uniqueness and matching counts make this an exact check.
        require(sql(f"""SELECT count(*) FROM (SELECT {TENANT}::uuid,'synthetic',1,sha256(int8send(i)),(i%100)::int
                       FROM generate_series(1::bigint,{n}) i EXCEPT ALL SELECT * FROM membership) delta;""") == '0',
                'snapshot replay diverged')
        sql("DROP TABLE staging;")
    else:
        load()
    require(sql(f"SELECT * FROM resolve({KEY},1)") == '', 'unpublished read')
    sql(f"""INSERT INTO publication SELECT {TENANT},'synthetic',1
           WHERE (SELECT count(*) FROM membership)={n}; ANALYZE membership;""")
    query = f"SELECT * FROM resolve({KEY},1);"
    require(sql(query) == '1', 'lookup mismatch')
    plan = json.loads(sql('EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) ' + query))
    require('membership_pkey' in json.dumps(plan), 'unexpected scan')
    aggregate = sql('SELECT count(*),min(c),max(c) FROM (SELECT segment,count(*) c FROM membership GROUP BY segment) s;')
    require(aggregate == f'100\t{n//100}\t{n//100}', 'aggregate mismatch')
    size = int(sql("SELECT pg_total_relation_size('membership');"))
    barrier(sql)
    sql(f"DELETE FROM membership WHERE tenant={TENANT} AND namespace='synthetic' AND token=sha256(int8send(1));")
    require(sql("SELECT count(*),count(*) FILTER(WHERE token=sha256(int8send(1))) FROM membership;")
            == f'{n-1}\t0', 'purge mismatch')
    return dict(rows=n, import_seconds=round(seconds,3), bytes=size, plan=plan, replay=True,
                deny_during_read=True, stale_epoch_refused=True, deleted_rows=1)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--rows', type=int, choices=[100000,1000000,10000000], required=True)
    args = parser.parse_args()
    with database(PG, sql_timeout=600) as sql:
        data = exercise(sql, args.rows)
    args.output.write_text(json.dumps(data, indent=2)+'\n')
