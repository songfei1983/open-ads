"""SQL-only probes for the one-row PG-02 fixture."""
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import time

CLAIM = Path(__file__).with_name('claims.sql').read_text()


def require(ok, label):
    if not ok:
        raise RuntimeError(label)


def check_transactions(pg):
    def ssp(sql):
        return pg(sql, 'ssp', 'ssp_app')

    tenant = ssp("SELECT encode(tenant_id,'hex') FROM tenant;")
    key = f"decode('{tenant}','hex')"
    ssp("UPDATE ssp_billable_outbox SET attempt_count=0,next_attempt_at='2026-12-13',status='pending';")
    claim = CLAIM + f"EXECUTE claim({key},'2026-12-13',1,'10 seconds');"
    with ThreadPoolExecutor(max_workers=1) as pool:
        first = pool.submit(ssp, "SET application_name='pg02_claim'; BEGIN; " + claim +
                            " SELECT pg_sleep(3); COMMIT;")
        for _ in range(40):
            if pg("SELECT count(*) FROM pg_stat_activity WHERE application_name='pg02_claim' "
                  "AND wait_event='PgSleep';", 'ssp') == '1':
                break
            time.sleep(.05)
        else:
            raise RuntimeError('worker did not hold claim lock')
        require(ssp("SET statement_timeout='1s';" + claim) == '' and not first.done(), 'claim not skipped')
        claimed = first.result()
    event, attempt = claimed.split('\t')
    require(attempt == '1' and not ssp(claim), 'lease not exclusive')
    require(not ssp(CLAIM + "EXECUTE claim(decode(repeat('fe',16),'hex'),'2026-12-14',1,'10 seconds');"),
            'wrong tenant claimed row')
    replay = ssp(CLAIM + f"EXECUTE claim({key},'2026-12-13 00:00:10',1,'10 seconds');")
    require(replay == event+'\t2', 'expired claim was not recovered')
    for attempt, expected in [(1, ''), (2, '2'), (2, '')]:
        ack = ssp(f"""UPDATE ssp_billable_outbox SET published_at='2026-12-13 00:00:11',status='delivered'
            WHERE tenant_id={key} AND event_id=decode('{event}','hex') AND attempt_count={attempt}
            AND status='sending' AND published_at IS NULL RETURNING attempt_count;""")
        require(ack == expected, 'stale acknowledgement')
    for service, table in [('ssp', 'publisher_payable_ledger'), ('dsp', 'advertiser_spend_ledger')]:
        sql = f"""BEGIN;
            DO $$ DECLARE r {table}%ROWTYPE;
            BEGIN
                SELECT * INTO STRICT r FROM {table} WHERE entry_type='billable';
                r.reverses_entry_id:=r.entry_id;
                r.entry_id:=decode(repeat('77',16),'hex');
                r.idempotency_key:=decode(repeat('88',32),'hex');
                r.entry_type:='reversal';
                r.amount_micros:=-r.amount_micros;
                INSERT INTO {table} SELECT r.* ON CONFLICT (tenant_id,idempotency_key) DO NOTHING;
            END $$;
            SELECT count(*),sum(amount_micros) FROM {table}; COMMIT;"""
        for _ in range(2):
            require(pg(sql, service, service+'_app') == '2\t0', 'reversal mismatch')
    return {'claim_skip_locked': True, 'stale_ack_fenced': True, 'tenant_filter': True,
            'lease_reclaim': True, 'reversal_replay': ['ssp', 'dsp']}
