"""Export allowlisted aggregates from a completed local viewability load run."""
import argparse
import hashlib
import json
import statistics
from pathlib import Path


def contention(report):
    """Counters include concurrent work across each snapshot interval."""
    def delta(start, end, key):
        difference = float(end[key]) - float(start[key])
        if difference < 0:
            raise ValueError(f'counter reset: {key}')
        return difference

    before, after = (report[key]['db_status'] for key in ('baseline', 'final'))
    pools = {}
    for service in ('dspa', 'dspb'):
        start, end = (report[key][service] for key in ('metrics_before', 'metrics_after'))
        pools[service] = dict(
            limit=int(end['open_ads_dsp_db_max_open_connections']),
            sampled_peak_in_use=int(max(s['metrics'][service]['open_ads_dsp_db_in_use_connections']
                                        for s in report['samples'])),
            waits=int(delta(start, end, 'open_ads_dsp_db_waits_total')),
            wait_seconds=round(delta(start, end, 'open_ads_dsp_db_wait_seconds_total'), 6))
    return dict(dsp_pools=pools,
                innodb_row_lock_waits=int(delta(before, after, 'INNODB_ROW_LOCK_WAITS')),
                innodb_row_lock_ms=int(delta(before, after, 'INNODB_ROW_LOCK_TIME')))


def loss_settlements(report):
    """Older images do not expose these counters. Never report missing data as zero."""
    result = {}
    for service in ('dspa', 'dspb'):
        start, end = (report[key][service] for key in ('metrics_before', 'metrics_after'))
        values = {}
        for label, suffix in [('calls', 'duration_seconds_count'), ('failures', 'failures_total'),
                              ('timeouts', 'timeouts_total'), ('seconds', 'duration_seconds_sum')]:
            key = 'open_ads_dsp_budget_' + suffix + '{operation="loss_settlement"}'
            if key not in start and key not in end:
                continue
            difference = end[key] - start[key]
            if difference < 0:
                raise ValueError(f'counter reset: {key}')
            values[label] = round(difference, 6) if label == 'seconds' else int(difference)
        if values:
            result[service] = values
    return result


def settlement_stages(report):
    """Aggregate only known labels. Missing old counters do not imply zero time."""
    result = {}
    for role in ('dspa', 'dspb'):
        start, end = (report[key][role] for key in ('metrics_before', 'metrics_after'))
        for outcome in ('loss', 'billable'):
            for stage in ('queue', 'connection', 'begin', 'replay', 'lease_lock', 'lease_write',
                          'account_write', 'receipt', 'attribution', 'delivery', 'ledger', 'commit', 'runtime_pair'):
                labels = f'{{outcome="{outcome}",stage="{stage}"}}'
                values = {}
                for label, suffix in [('calls', 'duration_seconds_count'), ('seconds', 'duration_seconds_sum'),
                                      ('slow_25ms', 'slow_total')]:
                    key = f'open_ads_dsp_settlement_{suffix}{labels}'
                    if key not in start and key not in end:
                        continue
                    diff = end[key] - start[key]
                    if diff < 0:
                        raise ValueError(f'counter reset: {key}')
                    values[label] = round(diff, 6) if label == 'seconds' else int(diff)
                if values:
                    if len(values) != 3:
                        raise ValueError(f'incomplete stage: {labels}')
                    result.setdefault(role, {}).setdefault(outcome, {})[stage] = values
    return result


def decision_errors(report):
    result = {}
    for service in ('dspa', 'dspb'):
        start, end = (report[key][service] for key in ('metrics_before', 'metrics_after'))
        if 'open_ads_dsp_decision_canceled_total' not in start and 'open_ads_dsp_decision_canceled_total' not in end:
            continue
        counts = {}
        for label in ('errors', 'timeouts', 'canceled', 'other_errors'):
            key = f'open_ads_dsp_decision_{label}_total'
            counts[label] = int(end[key] - start[key])
            if counts[label] < 0:
                raise ValueError(f'counter reset: {key}')
        result[service] = counts
    return result


def outbox_observation(report):
    """Return only fixed stage totals and timings. Old releases lack stage counters."""
    before, after = (report[key]['ssp'] for key in ('metrics_before', 'metrics_after'))
    prefix = 'open_ads_ssp_outbox_'
    if not any(key.startswith(prefix) for key in (*before, *after)):
        return None
    result = {}
    for stage in ('claim', 'callback', 'ack'):
        values = {}
        for name, suffix in (('calls', 'calls_total'), ('failures', 'failures_total'),
                             ('seconds', 'duration_seconds_sum')):
            key = f'{prefix}{suffix}{{stage="{stage}"}}'
            value = after[key] - before[key]
            if value < 0:
                raise ValueError(f'counter reset: {key}')
            values[name] = round(value, 6) if name == 'seconds' else int(value)
        result[stage] = values
    durations = [s['observation_intervals']['database']['seconds'] for s in report['samples']]
    result['database_sample_ms'] = dict(median=round(statistics.median(durations)*1000, 3),
                                        maximum=round(max(durations)*1000, 3))
    return result


def summary(raw):
    report = json.loads(raw)
    if not report['window_completed'] or not report['samples']:
        raise ValueError('no completed measurement window')
    load = report['load']
    final, baseline = report['final'], report['baseline']
    before, after = (report[key]['ssp'] for key in ('metrics_before', 'metrics_after'))
    samples = report['samples']

    def difference(key):
        return int(after[key] - before[key])

    def stage(data):
        views = data.get('viewability')
        result = dict(target=data['target'], concurrency_limited=data['concurrency_limited'],
                    not_sent=data['not_sent'], written=data['written_in_window'], accepted=data['outcomes'].get('accepted', 0),
                    no_fill=data['outcomes'].get('no_fill', 0), outcomes=data['outcomes'],
                    impression_writes=data['billable']['impression_written'],
                    impression_http_status=data['billable']['impression_http_status'],
                    transport=data['billable']['stage_transport_errors'],
                    sdk_p99_ms=data['billable']['sdk']['p99_ms'],
                    operation_p95_ms=data['p95_ms'], operation_p99_ms=data['p99_ms'])

        if views is not None:
            result.update(first=views['first'], replay=views['replay'], synthetic_visible=views['visible'],
                          synthetic_below=views['below'], view_latency=views['latency'])
        return result

    notices = {}
    for label, key in [('sent', 'open_ads_ssp_notices_sent_total'),
                       ('failed', 'open_ads_ssp_notices_failed_total'),
                       ('retries', 'open_ads_ssp_notice_retries_total')]:
        if key in before and key in after:
            notices[label] = difference(key)
            if notices[label] < 0:
                raise ValueError(f'counter reset: {key}')

    losses = loss_settlements(report)
    decisions = decision_errors(report)
    optional = {}
    if report.get('capacity_scope') in ('local', 'release'):
        optional['capacity_scope'] = report['capacity_scope']
    if 'warmup_metrics_before' in report:
        optional['warmup_decision_errors'] = decision_errors({
            'metrics_before': report['warmup_metrics_before'], 'metrics_after': report['metrics_before']})
    stages = settlement_stages(report)
    if stages:
        optional["settlement_stages"] = stages
    outbox = outbox_observation(report)
    if outbox:
        optional['outbox'] = outbox
    if losses:
        optional['loss_settlements'] = losses
    if decisions:
        optional['decision_errors'] = decisions
    return dict(notices=notices, **optional,
                viewability='viewability' in load, revision=report['revision'], report_sha256=hashlib.sha256(raw).hexdigest(),
                profile=report['acceptance_profile'], passed=report['passed'],
                failed_checks=report['failed_checks'], warmup_checks=report['warmup_checks'],
                qps=load['target_qps'], duration_seconds=report['duration_seconds'],
                warmup_seconds=report['warmup_seconds'], warmup=stage(report['warmup']),
                warmup_component_errors=report['warmup_component_deltas'],
                warmup_minutes=[dict(sdk_count=m['sdk']['count'], sdk_p99_ms=m['sdk']['p99_ms'],
                                     accepted=m['outcomes'].get('accepted', 0))
                                for m in report['warmup']['billable']['minutes']],
                window=stage(load), samples=len(samples), contention=contention(report),
                server={outcome:difference('open_ads_ssp_viewability_total{outcome="'+outcome+'"}')
                        for outcome in ('viewable','below_threshold','unmatched','overflow','missing')},
                sdk_impressions={outcome:difference('open_ads_ssp_impression_reports_total{source="sdk",outcome="'+outcome+'"}')
                                 for outcome in ('accepted','duplicate','rejected','unavailable')},
                view_pending=after['open_ads_ssp_viewability_pending'],
                view_peak_pending=max(s['metrics']['ssp']['open_ads_ssp_viewability_pending'] for s in samples),
                ssp_memory_peak_bytes=round(max(s['containers']['ssp']['memory_usage_bytes'] for s in samples)),
                ssp_heap_peak_bytes=int(max(s['metrics']['ssp']['open_ads_go_heap_alloc_bytes'] for s in samples)),
                outbox_peak_pending=max(s['database']['pending'] for s in samples),
                outbox_oldest_seconds=max(s['database']['oldest_pending_seconds'] for s in samples),
                drain_seconds=report['drain_seconds'], final_pending=final['pending'],
                quarantined=final['quarantined'], budget_errors=final['budget_errors'],
                underflow=final['underflow'], amount_micros=report['amount_micros'],
                ledger_delta={k:final[k]-baseline[k] for k in
                              ('payable_count','spend_count','payable_micros','spend_micros')},
                component_errors=report['component_error_totals'])


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('report', type=Path)
    args = parser.parse_args()
    print(json.dumps(summary(args.report.read_bytes()), indent=2, allow_nan=False))
