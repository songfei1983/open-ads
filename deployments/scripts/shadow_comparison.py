"""Summarize local shared-sandbox shadow runs without exporting private samples."""
import argparse
import hashlib
import json
import math
from pathlib import Path

MODEL = Path(__file__).resolve().parents[2] / 'dsp/internal/dsp/prediction/testdata/tenant.json'


def bidder(report, role, digest):
    before, after = (report[key][role] for key in ('metrics_before', 'metrics_after'))
    state = 'active' if digest else 'disabled'
    expected = f'open_ads_dsp_shadow_info{{state="{state}",sha256="{digest}"}}'
    for point in (before, after):
        if {k: v for k, v in point.items() if k.startswith('open_ads_dsp_shadow_info{')} != {expected: 1}:
            raise ValueError(f'unexpected {role} shadow version or state')

    def delta(name):
        key = 'open_ads_dsp_' + name
        value = after[key] - before[key]
        if not math.isfinite(value) or value < 0:
            raise ValueError(f'invalid {role} counter {key}')
        return value

    decisions = delta('decision_duration_seconds_count')
    no_bids = delta('decision_no_bids_total')
    scored, invalid, cold, seconds, ctr, cvr = (delta(f'shadow_{k}_total') for k in
        ('scored', 'invalid_tag', 'cold', 'duration_seconds', 'pctr', 'pcvr'))
    qps = report['load']['target_qps']
    if qps not in (100, 300) or decisions != report['duration_seconds'] * qps or no_bids > decisions:
        raise ValueError(f'incomplete {role} decisions')
    if digest and (scored <= 0 or scored != decisions - no_bids or seconds <= 0):
        raise ValueError(f'incomplete {role} shadow coverage')
    if not digest and any((scored, cold, seconds, ctr, cvr)):
        raise ValueError(f'unexpected {role} predictions in control')
    if invalid or max(cold, ctr, cvr) > scored:
        raise ValueError(f'invalid {role} scores')
    reserve_timeouts = delta('budget_timeouts_total{operation="reserve"}')
    return dict(reserve_timeouts=int(reserve_timeouts), decisions=int(decisions), no_bids=int(no_bids), scored=int(scored),
                cold=int(cold), invalid=int(invalid), mean_us=seconds*1e6/scored if scored else None,
                mean_pctr=ctr/scored if scored else None, mean_pcvr=cvr/scored if scored else None)


def summarize(path, duration, digest):
    raw = (path / 'capacity-report.json').read_bytes()
    report = json.loads(raw)
    sandbox = json.loads((path / 'report.json').read_bytes())
    if (report['duration_seconds'] != duration or report['acceptance_profile'] != 'local-dev'
            or report['notice_routing'] != 'per-instance' or not report['window_completed']
            or report['revision'] != sandbox['revision']):
        raise ValueError('incompatible or incomplete run')
    load = report['load']
    end = report['final']
    ledger = {k: end[k] - report['baseline'][k] for k in
              ('payable_count', 'payable_micros', 'spend_count', 'spend_micros')}
    known = any(step['step'] == 'synthetic-shadow-fixture' and step.get('sha256') == digest
                and step.get('known_placement_verified') is True for step in sandbox['steps'])
    result = dict(qps=load['target_qps'], known_probe=known, revision=report['revision'], capacity_sha256=hashlib.sha256(raw).hexdigest(),
                  start=load['window_started_at'], duration_seconds=duration, model_sha256=digest or None,
                  warmup_seconds=report['warmup_seconds'], written=load['written_in_window'],
                  impression_writes=load['billable']['impression_written'],
                  accepted=load['outcomes'].get('accepted', 0), amount_micros=report['amount_micros'],
                  operation_ms={k:load[k+'_ms'] for k in ('p50','p95','p99')},
                  sdk_p99_ms=load['billable']['sdk']['p99_ms'], ledger=ledger,
                  budget_errors=end['budget_errors'], underflow=end['underflow'],
                  pending=end['pending'], quarantined=end['quarantined'], drain_seconds=report['drain_seconds'],
                  max_sampled_pending=max(s['database']['pending'] for s in report['samples']),
                  failed_checks=report['failed_checks'], component_errors=report['component_error_totals'],
                  sandbox_passed=sandbox['passed'], capacity_passed=report['passed'],
                  bidders={r:bidder(report,r,digest) for r in ('dspa','dspb')})
    accepted = result['accepted']
    result['reconciled'] = (ledger['payable_count'] == ledger['spend_count'] == accepted
                            and ledger['payable_micros'] == ledger['spend_micros'] == accepted * report['amount_micros']
                            and not any(result[k] for k in ('budget_errors','underflow','pending','quarantined')))
    return result


def compare(control, enabled, sustained, probe=None):
    digest = hashlib.sha256(MODEL.read_bytes()).hexdigest()
    runs = dict(control=summarize(control,20,''), shadow=summarize(enabled,20,digest),
                sustained=summarize(sustained,600,digest))
    if probe:
        runs['probe'] = summarize(probe,20,digest)
        if not runs['probe']['known_probe']:
            raise ValueError('missing known-placement verification')
    if len({(r['revision'],r['amount_micros'],r['qps']) for r in runs.values()}) != 1:
        raise ValueError('different revisions, prices or rates')
    return dict(profile='local-dev', qps=runs['control']['qps'], synthetic=True, runs=runs,
                passed=all(r['reconciled'] and r['sandbox_passed'] and r['capacity_passed'] and not r['failed_checks']
                           for r in runs.values()))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('control','enabled','sustained'):
        parser.add_argument(name,type=Path)
    parser.add_argument('--probe',type=Path)
    args = parser.parse_args()
    result = compare(args.control,args.enabled,args.sustained,args.probe)
    print(json.dumps(result,indent=2,allow_nan=False))
    raise SystemExit(0 if result['passed'] else 1)
