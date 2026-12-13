"""Export allowlisted capacity metrics, including partial runs, without fixture secrets."""
import hashlib
import json
from pathlib import Path
import sys


def summary(folder):
    raw = (folder / 'capacity-report.json').read_bytes()
    d = json.loads(raw)
    run = json.loads((folder / 'report.json').read_bytes())
    if d['revision'] != run['revision']:
        raise ValueError('mismatched release')
    result = {k: d[k] for k in ('revision', 'started_at', 'database_engine', 'duration_seconds',
                                'warmup_seconds', 'acceptance_profile', 'phase', 'passed')}
    result.update(report_sha256=hashlib.sha256(raw).hexdigest(), sandbox_passed=run['passed'],
                  smooth_outbox=run["smooth_outbox"], isolate_win_pool=run["isolate_win_pool"],
                  postgres_settings=run.get('postgres_settings'), postgres_version=run.get('postgres_version'), sample_errors=len(d['sample_errors']),
                  triggered=d.get('triggered_component_errors'), checks=d.get('checks'))
    if d.get('observation_mode') == 'continuous':
        result.update(window_completed=d['window_completed'], failed_checks=d.get('failed_checks'),
                      component_error_totals=d.get('component_error_totals'),
                      warmup_checks=d.get('warmup_checks'))
    samples = d['samples']
    result['last_sample_seconds'] = round(samples[-1]['elapsed_seconds'], 2) if samples else None
    for key in ('pending', 'oldest_pending_seconds', 'budget_errors', 'quarantined', 'underflow'):
        result['peak_' + key] = max((s['database'][key] for s in samples), default=None)
    result['peak_lock_waiters'] = max((s['database']['db_status']['PG_LOCK_WAITERS']
                                       for s in samples), default=None)
    end = d.get('final') or d.get('partial_final')
    if end and 'baseline' in d:
        result['partial'] = 'final' not in d
        result['pending_end'] = end['pending']
        result['ledger_delta'] = {k: end[k] - d['baseline'][k] for k in
                                  ('payable_count', 'payable_micros', 'spend_count', 'spend_micros')}
    if 'load' in d:
        load = d['load']
        for key in ('target_qps', 'written_in_window', 'p95_ms', 'p99_ms'):
            result[key] = load[key]
        result['sdk_p99_ms'] = load['billable']['sdk']['p99_ms']
        result['drain_seconds'] = d.get('drain_seconds')
    return result


if __name__ == '__main__':
    print(json.dumps({Path(p).name: summary(Path(p)) for p in sys.argv[1:]}, indent=2))
