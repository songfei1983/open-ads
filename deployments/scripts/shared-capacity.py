#!/usr/bin/env python3
"""Measure a fixed shared mTLS candidate, retaining private samples and safe totals."""
import datetime
import importlib.util
import json
import math
import os
from pathlib import Path
import platform
import re
import signal
import statistics
import subprocess
import time
from types import SimpleNamespace

REPO = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('soak', REPO / 'ssp/scripts/soak-load.py')
soak = importlib.util.module_from_spec(spec)
spec.loader.exec_module(soak)
APPLICATIONS = ('ssp', 'dspa', 'dspb', 'dmp')
ROLES = (*APPLICATIONS, 'console', 'mariadb', 'valkey', 'clickhouse')
RUNTIME_KEYS = ('open_ads_go_heap_alloc_bytes', 'open_ads_go_gc_cycles_total', 'open_ads_go_goroutines')
POOL_KEYS = ('max_open_connections','open_connections','in_use_connections','idle_connections','waits_total',
             'wait_seconds_total','max_idle_closed_total','idle_time_closed_total','lifetime_closed_total')
PROFILES = ('strict', 'local-dev')
DISK_FLOOR_BYTES = 1024**3


def require(condition):
    if not condition:
        raise RuntimeError('shared capacity acceptance failed')


def capacity_qps(profile, scope):
    require(profile in PROFILES)
    if scope == 'local':
        require(profile == 'local-dev')
        return 100
    require(scope == 'release')
    return 300


def stamp():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def database_disk(container):
    raw = subprocess.check_output(['docker', 'exec', container, 'df', '-Pk', '/var/lib/mysql'], text=True, timeout=8)
    rows = raw.splitlines()
    require(len(rows) == 2)
    values = rows[1].split()
    require(len(values) == 6 and all(value.isdecimal() for value in values[1:4]))
    total, used, available = (int(value)*1024 for value in values[1:4])
    require(0 < total and 0 <= used <= total and 0 <= available <= total)
    return {'total_bytes': total, 'available_bytes': available}


def size(value):
    match = re.fullmatch(r'([0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)\s*(B|kB|MB|GB|TB|KiB|MiB|GiB|TiB)', value.strip())
    require(match is not None)
    factors = {'B': 1, 'kB': 1000, 'MB': 1000**2, 'GB': 1000**3, 'TB': 1000**4,
               'KiB': 1024, 'MiB': 1024**2, 'GiB': 1024**3, 'TiB': 1024**4}
    result = float(match[1]) * factors[match[2]]
    require(math.isfinite(result))
    return result


def container_stats(raw, containers):
    result = {}
    for line in raw.splitlines():
        row = json.loads(line)
        matches = [role for role, identifier in containers.items() if identifier.startswith(row['ID'])]
        require(len(matches) == 1)
        role = matches[0]
        require(role not in result)
        network = [size(v) for v in row['NetIO'].split('/')]
        disk = [size(v) for v in row['BlockIO'].split('/')]
        require(len(network) == len(disk) == 2)
        result[role] = {'cpu_percent': float(row['CPUPerc'].removesuffix('%')),
                        'memory_usage_bytes': size(row['MemUsage'].split('/')[0]),
                        'memory_percent': float(row['MemPerc'].removesuffix('%')), 'pids': int(row['PIDs']),
                        'network_rx_bytes': network[0], 'network_tx_bytes': network[1],
                        'disk_read_bytes': disk[0], 'disk_write_bytes': disk[1]}
        require(all(math.isfinite(v) and v >= 0 for v in result[role].values()))
    require(result.keys() == containers.keys())
    return result


def observe_container_stats(root, containers):
    raw = subprocess.check_output(['docker', 'stats', '--no-stream', '--format', '{{json .}}', *containers.values()], text=True, timeout=8)
    try:
        return container_stats(raw, containers)
    except Exception:
        (root/'container-stats-failed.jsonl').write_text(raw)
        raise


def classified_auction_results(outcomes, stages, transports):
    accepted, no_fill, timeout = (outcomes.get(key, 0) for key in ('accepted','no_fill','transport_error'))
    sdk = {key:value for key,value in (('no_fill',no_fill),('transport_error',timeout)) if value}
    expected = ({'sdk':sdk} if sdk else {}) | ({'impression':{'accepted':accepted}} if accepted else {})
    return (all(type(value) is int and value >= 0 for value in outcomes.values())
            and set(outcomes) <= {'accepted','no_fill','transport_error'} and stages == expected
            and transports == ({'sdk':{'timeout':timeout}} if timeout else {}))


def local_load_checks(load, target):
    billable, outcomes = load['billable'], load['outcomes']
    accepted, timeout = outcomes.get('accepted',0), outcomes.get('transport_error',0)
    minutes = billable['minutes']
    return {
        'classified_auction_results': classified_auction_results(outcomes, billable.get('stage_outcomes',{}), billable.get('stage_transport_errors',{}))
            and load['transport_errors'] == ({'timeout':timeout} if timeout else {}) and sum(outcomes.values()) == target,
        'auction_availability': accepted*1000 >= target*999,
        'minute_availability': bool(minutes) and sum(m['sdk']['count'] for m in minutes) == target
            and all(m['sdk']['count'] > 0 and sum(m['outcomes'].values()) == m['sdk']['count']
                    and m['outcomes'].get('accepted',0)*100 >= m['sdk']['count']*99
                    and classified_auction_results(m['outcomes'],m.get('stage_outcomes',{}),m.get('stage_transport_errors',{})) for m in minutes)
            and all(sum(m['outcomes'].get(key,0) for m in minutes) == outcomes.get(key,0) for key in ('accepted','no_fill','transport_error')),
        'all_impressions_written': billable['impression_written'] == accepted and billable['impression']['count'] == accepted,
        'all_first_impressions_accepted': sum(billable['impression_http_status'].values()) == accepted
            and all(200 <= int(status) < 300 for status in billable['impression_http_status']),
        'no_http_failures': all(int(status) == 0 or 200 <= int(status) < 300 for status in load['http_status']),
    }


def notice_checks(report, qps):
    samples = report['samples']
    base, final = report['baseline'], report['final']
    metrics = [s['metrics']['ssp'] for s in samples] + [report['metrics_after']['ssp']]
    errors = 'open_ads_ssp_notice_outbox_stats_errors_total'
    age = 'open_ads_ssp_notice_outbox_stats_age_seconds'
    drained = all(d.get('notice_pending') == d.get('notice_failed') == 0 for d in (base, final))
    reconciled = True
    if report.get('acceptance_profile','strict') == 'strict':
        reconciled = 'notice_delivered' in final and 'notice_delivered' in base and (
            final['notice_delivered'] - base['notice_delivered'] == 2*qps*report['duration_seconds'])
    return {
        'steady_notices': bool(samples) and all(
            0 <= d.get('notice_pending', -1) <= 10*qps and 0 <= d.get('notice_oldest', -1) <= 5
            and d.get('notice_failed') == 0 for d in (s['database'] for s in samples)),
        'durable_notice_count': reconciled,
        'notices_drained': drained and report['drain_seconds'] <= 60,
        'notice_stats_fresh': all(isinstance(m.get(age), (int,float)) and 0 <= m[age] <= 30
                                  and m.get(errors) == 0 for m in metrics),
    }


def checks(report, amount):
    profile = report.get('acceptance_profile','strict')
    # Reports predating capacity scopes were all measured at 300 QPS.
    qps = capacity_qps(profile, report.get('capacity_scope', 'release'))
    target = qps * report['duration_seconds']
    load = report['load']
    base = dict(report, metrics_before={'8080': report['metrics_before']['ssp']},
                metrics_after={'8080': report['metrics_after']['ssp']})
    result = soak.check_result(base, target, amount)
    result.update(notice_checks(report, qps))
    samples = report['samples']
    elapsed = [s['elapsed_seconds'] for s in samples]
    minutes = load['billable']['minutes']
    result.update({
        'declared_window': load['window_seconds'] == report['duration_seconds'] and load['target_qps'] == qps and load['target'] == target,
        'no_schedule_loss': load['not_sent'] == load['written_after_window'] == load['not_written'] == load['missed_schedule'] == load['concurrency_limited'] == 0,
        'complete_operation_latency': load['p95_ms'] <= 100 and load['p99_ms'] <= 100,
        'minute_coverage': len(minutes) == math.ceil(report['duration_seconds'] / 60) and all(m['sdk']['count'] > 0 for m in minutes),
        'sample_coverage': len(samples) >= max(2, report['duration_seconds'] // 30) and elapsed[0] <= min(15, report['duration_seconds']/2)
                           and report['duration_seconds'] - elapsed[-1] <= min(30, report['duration_seconds']/2)
                           and all(0 < b-a <= 30 for a, b in zip(elapsed, elapsed[1:])),
        'steady_outbox': all(s['database']['pending'] <= 600 and s['database']['oldest_pending_seconds'] <= 5 for s in samples),
        'memory_boundary': all(c['memory_percent'] < 95 for s in samples for c in s['containers'].values()),
        'disk_headroom': all(s['database_disk']['available_bytes'] >= DISK_FLOOR_BYTES for s in samples),
        'stable_containers': report['containers_before'] == report['containers_after'] and all(v['running'] and not v['oom_killed'] for v in report['containers_after'].values()),
        'all_containers_sampled': set(report['containers_before']) == set(ROLES) and all(set(s['containers']) == set(ROLES) for s in samples),
        'drain_deadline': report['drain_seconds'] <= 60,
        'both_bidders': all(report['metrics_after'][svc]['open_ads_dsp_decision_duration_seconds_count'] - report['metrics_before'][svc]['open_ads_dsp_decision_duration_seconds_count'] == target for svc in ('dspa', 'dspb')),
        'real_fanout': report['metrics_after']['ssp']['open_ads_ssp_dsp_calls_total'] - report['metrics_before']['ssp']['open_ads_ssp_dsp_calls_total'] == 2 * target,
        'no_component_errors': all(report['metrics_after'][svc]['open_ads_http_errors_total'] == report['metrics_before'][svc]['open_ads_http_errors_total'] for svc in APPLICATIONS)
                               and all(report['metrics_after'][svc]['open_ads_dsp_decision_errors_total'] == report['metrics_before'][svc]['open_ads_dsp_decision_errors_total'] for svc in ('dspa', 'dspb')),
        'all_notices_delivered': report['metrics_after']['ssp']['open_ads_ssp_notices_failed_total'] == report['metrics_before']['ssp']['open_ads_ssp_notices_failed_total'],
    })
    if report.get('observation_mode') == 'continuous':
        result['warmup_healthy'] = bool(report['warmup_checks']) and all(report['warmup_checks'].values())
        result['observed_components_healthy'] = not report.get('triggered_component_errors')
    if profile == 'local-dev':
        for key in ('no_transport_errors','no_bidder_errors','all_minutes_healthy','no_component_errors'):
            del result[key]
        result.update(local_load_checks(load,target))
        accepted = load['outcomes'].get('accepted',0)
        result['payable_reconciled'] = report['final']['payable_count']-report['baseline']['payable_count'] == accepted and report['final']['payable_micros']-report['baseline']['payable_micros'] == accepted*amount
        result['spend_reconciled'] = report['final']['spend_count']-report['baseline']['spend_count'] == accepted and report['final']['spend_micros']-report['baseline']['spend_micros'] == accepted*amount
        result['no_unclassified_component_failures'] = not component_errors(report['metrics_before'],report['metrics_after'],profile,target)
        result['warmup_and_window_components'] = not component_errors(report.get('warmup_metrics_before',report['metrics_before']),report['metrics_after'],profile,target+qps*report['warmup_seconds'])
        timeouts = report['metrics_after']['ssp']['open_ads_ssp_dsp_timeouts_total']-report['metrics_before']['ssp']['open_ads_ssp_dsp_timeouts_total']
        result['both_bidders'] = all(target-target//1000 <= report['metrics_after'][svc]['open_ads_dsp_decision_duration_seconds_count']-report['metrics_before'][svc]['open_ads_dsp_decision_duration_seconds_count'] <= target
            and target-(report['metrics_after'][svc]['open_ads_dsp_decision_duration_seconds_count']-report['metrics_before'][svc]['open_ads_dsp_decision_duration_seconds_count']) <= timeouts for svc in ('dspa','dspb'))
    return result


def component_errors(before, after, profile='strict', target=0):
    require(profile in PROFILES)
    result = {}
    for role in APPLICATIONS:
        keys = ['open_ads_http_errors_total']
        if role == 'ssp':
            keys += ['open_ads_ssp_dsp_errors_total','open_ads_ssp_dsp_timeouts_total','open_ads_ssp_notices_failed_total']
            if profile == 'local-dev':
                keys += [key for key in ('open_ads_ssp_bids_invalid_response_total','open_ads_ssp_bids_currency_mismatch_total','open_ads_ssp_bids_creative_rejected_total') if key in before[role] and key in after[role]]
        elif role in ('dspa','dspb'):
            keys += ['open_ads_dsp_decision_errors_total','open_ads_dsp_decision_timeouts_total']
        changed = {key:after[role][key]-before[role][key] for key in keys if after[role][key] != before[role][key]}
        if profile == 'local-dev' and not any(value < 0 for value in changed.values()):
            if role == 'ssp':
                key = 'open_ads_ssp_dsp_timeouts_total'
                if changed.get(key,0) <= 2*(target//1000):changed.pop(key,None)
            elif role in ('dspa','dspb'):
                errors, timeouts = 'open_ads_dsp_decision_errors_total','open_ads_dsp_decision_timeouts_total'
                if changed.get(errors,0) == changed.get(timeouts,0) and changed.get(timeouts,0) <= target//1000:
                    changed.pop(errors,None);changed.pop(timeouts,None)
        if changed:result[role] = changed
    return result


def public_summary(report):
    require(report['passed'] is True and all(checks(report, report['amount_micros']).values()))
    load = report['load']
    samples = report['samples']
    require(report['host']['loader_system'] in ('Darwin', 'Linux') and report['host']['loader_architecture'] in ('arm64', 'aarch64', 'x86_64', 'amd64'))
    require(report['notice_routing'] in ('per-instance','concentrated-dspb'))
    require(report['host']['docker_cpus'] > 0 and report['host']['docker_memory_bytes'] > 0)
    require(all(math.isfinite(m['operation']['p99_ms']) and m['operation']['p99_ms'] >= 0 for m in load['billable']['minutes']))
    qps = load['target_qps']  # Verified against the selected scope by checks().
    target = qps * report['duration_seconds']
    accepted = load['outcomes']['accepted']
    result = {'revision': report['revision'], 'acceptance_profile':report.get('acceptance_profile','strict'), 'duration_seconds': report['duration_seconds'], 'qps': qps,
              'capacity_scope': report.get('capacity_scope', 'release'),
              'warmup_seconds': report['warmup_seconds'], 'primary_writes': load['written_in_window'],
              'accepted_impressions': load['outcomes']['accepted'], 'impression_writes': load['billable']['impression_written'],
              'impression_writes_after_primary_window': load['billable']['impression_written_after_window'],
              'both_ledger_deltas': accepted, 'both_ledger_micros_delta': accepted * report['amount_micros'],
              'auction_failures':target-accepted,'success_rate':accepted/target,
              'both_bidder_decisions':{role:int(report['metrics_after'][role]['open_ads_dsp_decision_duration_seconds_count']-report['metrics_before'][role]['open_ads_dsp_decision_duration_seconds_count']) for role in ('dspa','dspb')},
              'component_error_deltas':component_errors(report['metrics_before'],report['metrics_after']),
              'sdk_p95_ms': load['billable']['sdk']['p95_ms'], 'sdk_p99_ms': load['billable']['sdk']['p99_ms'],
              'operation_p95_ms': load['p95_ms'], 'operation_p99_ms': load['p99_ms'],
              'sample_count': len(samples), 'drain_seconds': report['drain_seconds'],
              'minimum_database_disk_available_bytes': min(s['database_disk']['available_bytes'] for s in samples),
              'max_pending': max(s['database']['pending'] for s in samples),
              'max_oldest_pending_seconds': max(s['database']['oldest_pending_seconds'] for s in samples),
              'all_checks_passed': True, 'resources': {}, 'runtime': {},
              'notice_routing': report['notice_routing'], 'database_pools': {},
              'host': {key: report['host'][key] for key in ('loader_system', 'loader_architecture', 'docker_cpus', 'docker_memory_bytes')},
              'minutes': [{'minute': int(m['minute']), 'accepted': int(m['outcomes'].get('accepted',0)),
                           'no_fill':int(m['outcomes'].get('no_fill',0)),'auction_timeouts':int(m.get('stage_transport_errors',{}).get('sdk',{}).get('timeout',0)),
                           'sdk_p99_ms': float(m['sdk']['p99_ms']), 'operation_p99_ms': float(m['operation']['p99_ms'])} for m in load['billable']['minutes']],
              'loader': {'peak_rss_bytes': max(s['loader']['rss_bytes'] for s in samples if s['loader'] is not None),
                         'max_cpu_percent': max(s['loader']['cpu_percent'] for s in samples if s['loader'] is not None)}}
    for role in ROLES:
        values = [s['containers'][role] for s in samples]
        first = [s['containers'][role] for s in samples if s['elapsed_seconds'] < min(300, report['duration_seconds']/2)]
        last = [s['containers'][role] for s in samples if s['elapsed_seconds'] >= max(report['duration_seconds']-300, report['duration_seconds']/2)]
        result['resources'][role] = {'max_cpu_percent': max(v['cpu_percent'] for v in values),
            'peak_memory_usage_bytes': max(v['memory_usage_bytes'] for v in values), 'max_memory_percent': max(v['memory_percent'] for v in values),
            'first_memory_median_bytes': statistics.median(v['memory_usage_bytes'] for v in first),
            'last_memory_median_bytes': statistics.median(v['memory_usage_bytes'] for v in last),
            **{key + '_delta': values[-1][key] - values[0][key] for key in ('network_rx_bytes', 'network_tx_bytes', 'disk_read_bytes', 'disk_write_bytes')}}
    for role in APPLICATIONS:
        values = [s['metrics'][role] for s in samples]
        result['runtime'][role] = {key: {'first': values[0][key], 'last': values[-1][key], 'max': max(v[key] for v in values)} for key in RUNTIME_KEYS}
    for role in ('dspa','dspb'):
        result['database_pools'][role] = {key: {'first': samples[0]['metrics'][role]['open_ads_dsp_db_'+key],
            'last': samples[-1]['metrics'][role]['open_ads_dsp_db_'+key],
            'max': max(s['metrics'][role]['open_ads_dsp_db_'+key] for s in samples)} for key in POOL_KEYS}
    result['database_status'] = {key: {'first': int(samples[0]['database']['db_status'][key]), 'last': int(samples[-1]['database']['db_status'][key])}
                                 for key in ('THREADS_CONNECTED', 'THREADS_RUNNING', 'INNODB_ROW_LOCK_WAITS', 'INNODB_ROW_LOCK_TIME')}
    return result


def capture_database_diagnostic(root, sql):
    query = 'SHOW ENGINE INNODB STATUS; SELECT trx_id,trx_state,trx_started,trx_wait_started,trx_mysql_thread_id,trx_rows_locked,trx_query FROM information_schema.INNODB_TRX; SELECT * FROM information_schema.INNODB_LOCK_WAITS;'
    encoding = 'utf-8'
    try:
        text = sql(query, timeout=8)
    except UnicodeDecodeError as error:
        # InnoDB may include binary UUID bytes; retain them before escaping text.
        (root/'database-diagnostic.bin').write_bytes(error.object)
        text = error.object.decode('utf-8', errors='backslashreplace')
        encoding = 'utf-8/backslashreplace; original bytes in database-diagnostic.bin'
    (root/'database-diagnostic.txt').write_text(text)
    return {'database_diagnostic_captured': True, 'database_diagnostic_text_encoding': encoding}


def view_checks(load, before, after):
    observations = load.get('viewability', {})
    accepted = load['outcomes'].get('accepted', 0)
    expected = {'viewable': observations.get('visible', -1),
                'below_threshold': observations.get('below', -1),
                'unmatched': accepted, 'overflow': 0, 'missing': 0}
    complete = True
    for label, count in expected.items():
        key = f'open_ads_ssp_viewability_total{{outcome="{label}"}}'
        if key not in before or key not in after or after[key] - before[key] != count:
            complete = False
    return {
        'view_first': accepted > 0 and observations.get('first') == {'accepted': accepted},
        'view_replay': observations.get('replay') == {'unmatched': accepted},
        'view_mixed': min(expected['viewable'], expected['below_threshold']) > 0
            and expected['viewable'] + expected['below_threshold'] == accepted,
        'view_reconciled': complete and after.get('open_ads_ssp_viewability_pending') == 0,
    }


def measure(root, revision, fixture, sender, environment, containers, metrics, sql, duration, routing, diagnostic=None, profile='strict', viewability=False, scope=None):
    if scope is None:
        scope = 'local' if profile == 'local-dev' else 'release'
    qps = capacity_qps(profile, scope)
    require(duration in (20, 600, 1800))
    sustained = duration in (600, 1800)
    report = {'revision': revision, 'duration_seconds': duration, 'warmup_seconds': 120 if sustained else 5,
              'amount_micros': fixture['amount_micros'], 'passed': False, 'phase': 'preparing',
              'samples': [], 'sample_errors': [], 'started_at': stamp(), 'notice_routing': routing, 'acceptance_profile':profile}
    report.update(capacity_scope=scope, observation_mode='continuous', window_completed=False)
    path = root / 'capacity-report.json'

    def save():
        temporary = root / 'capacity-report.tmp'
        temporary.write_text(json.dumps(report, indent=2) + '\n')
        temporary.replace(path)

    def snapshot(full=False):
        database = SimpleNamespace(sql=lambda query: sql(query, timeout=60 if full else 8))
        tenant = '00000000000000000000000000000001'
        state = soak.database_snapshot(database, fixture, tenant, full=full)
        # Keep load-time reads on active status ranges. Count delivered only at boundaries.
        statuses = "'pending','sending','failed'" + (",'delivered'" if full else "")
        notices = json.loads(database.sql(f"""SELECT JSON_OBJECT(
            'notice_pending', COALESCE(SUM(status IN ('pending','sending')),0),
            'notice_failed', COALESCE(SUM(status='failed'),0),
            'notice_delivered', COALESCE(SUM(status='delivered'),0),
            'notice_oldest', COALESCE(TIMESTAMPDIFF(MICROSECOND,
                MIN(IF(status IN ('pending','sending'),created_at,NULL)),UTC_TIMESTAMP(6))/1000000,0))
            FROM ssp_db.ssp_notice_outbox FORCE INDEX (idx_notice_outbox_due)
            WHERE tenant_id=UNHEX('{tenant}') AND status IN ({statuses});"""))
        state.update({k:v for k,v in notices.items() if k.startswith('notice_')})
        return state

    def drain(final=False):
        started = time.monotonic()
        while True:
            state = snapshot()
            empty = state['pending'] == state['notice_pending'] == 0
            if final and (empty or time.monotonic() - started >= 60):
                return time.monotonic() - started
            if empty:
                require(state['quarantined'] == 0)
                return time.monotonic() - started
            require(time.monotonic() - started < 60)
            time.sleep(.25)

    def states():
        rows = json.loads(subprocess.check_output(['docker', 'inspect', *containers.values()], text=True, timeout=10))
        return {role: {'id': row['Id'], 'started_at': row['State']['StartedAt'], 'running': row['State']['Running'],
                       'oom_killed': row['State']['OOMKilled'], 'restarts': row['RestartCount']}
                for role, row in zip(containers, rows)}

    def load(seconds, monitored):
        output = root / ('TLS-load.json' if monitored else 'TLS-warmup.json')
        with output.open('wb') as stream, (root / 'capacity-loader.log').open('ab') as log:
            process = subprocess.Popen([str(sender), '-placement', fixture['placement'], '-origin', fixture['origin'],
                '-billable', *(['-viewability'] if viewability else []), '-qps', str(qps), '-duration', f'{seconds}s'], env=environment, stdout=stream, stderr=log, start_new_session=True)
            started = time.monotonic()
            try:
                while monitored and process.poll() is None:
                    tick = time.monotonic()
                    intervals = {}

                    def observe(name, action):
                        beginning = time.monotonic()
                        started_at = stamp()
                        value = action()
                        intervals[name] = {'seconds': time.monotonic()-beginning, 'started_at': started_at, 'finished_at': stamp()}
                        return value

                    try:
                        service_metrics = observe('metrics', lambda: {role: metrics(role) for role in APPLICATIONS})
                        require(all(key in service_metrics[role] for role in APPLICATIONS for key in RUNTIME_KEYS))
                        previous = report['samples'][-1]['metrics'] if report['samples'] else report['metrics_before']
                        delta = component_errors(previous, service_metrics)
                        changed = component_errors(report['metrics_before'], service_metrics, profile, qps*duration)
                        if changed and 'triggered_component_errors' not in report:
                            report['triggered_component_errors'] = changed
                            report['error_observed_at'] = stamp()
                            report['error_metrics'] = service_metrics
                            if diagnostic is not None:
                                try:report['error_diagnostic'] = diagnostic()
                                except Exception as error:report['diagnostic_error_type'] = type(error).__name__
                            try:
                                report.update(capture_database_diagnostic(root, sql))
                            except Exception as error:
                                report['database_diagnostic_captured'] = False
                                report['database_diagnostic_error_type'] = type(error).__name__
                            print('Component errors observed; continuing load until window end', flush=True)
                        resources = observe('containers', lambda: observe_container_stats(root, containers))
                        state = observe('database', snapshot)
                        disk = observe('database_disk', lambda: database_disk(containers['mariadb']))
                        loader = None
                        if process.poll() is None:
                            observation = subprocess.run(['ps', '-p', str(process.pid), '-o', 'pcpu=,rss='], capture_output=True, text=True, timeout=2)
                            require(observation.returncode == 0 or process.poll() is not None)
                            if observation.returncode == 0:
                                raw = observation.stdout.split()
                                loader = {'cpu_percent': float(raw[0]), 'rss_bytes': int(raw[1])*1024}
                        report['samples'].append({'at': stamp(), 'elapsed_seconds': tick-started, 'metrics': service_metrics,
                            'database': state, 'containers': resources, 'loader': loader,
                            'component_error_deltas': delta,
                            'database_disk': disk,
                            'sampling_seconds': time.monotonic()-tick, 'observation_intervals': intervals})
                        if state['budget_errors'] or state['underflow'] or disk['available_bytes'] < DISK_FLOOR_BYTES or any(v['memory_percent'] >= 95 for v in resources.values()):
                            raise RuntimeError('shared capacity safety boundary')
                    except Exception as error:
                        report['sample_errors'].append({'at': stamp(), 'error_type': type(error).__name__})
                        save()
                        raise
                    save()
                    if len(report['samples']) % 6 == 0:
                        print(f'shared samples={len(report["samples"])} elapsed={int(tick-started)}s pending={state["pending"]}', flush=True)
                    require(time.monotonic()-started <= seconds+30)
                    try:
                        process.wait(timeout=max(0, 10 - (time.monotonic()-tick)))
                    except subprocess.TimeoutExpired:
                        pass
                code = process.wait(timeout=seconds+30 if not monitored else 30)
                if code:
                    raise subprocess.CalledProcessError(code, ['owned-sdk-load'])
            finally:
                if process.poll() is None:
                    os.killpg(process.pid, signal.SIGTERM)
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        os.killpg(process.pid, signal.SIGKILL)
                        process.wait()
        return json.loads(output.read_text())

    save()
    try:
        report['host'] = {'loader_system': platform.system(), 'loader_architecture': platform.machine(),
                          'docker_cpus': int(subprocess.check_output(['docker', 'info', '--format', '{{.NCPU}}'], text=True, timeout=10)),
                          'docker_memory_bytes': int(subprocess.check_output(['docker', 'info', '--format', '{{.MemTotal}}'], text=True, timeout=10))}
        report['database_disk_before'] = database_disk(containers['mariadb'])
        # Working reserve for this fixture, not a claim about production storage capacity.
        report['required_database_disk_bytes'] = (8 if sustained else 1)*DISK_FLOOR_BYTES
        save()
        require(report['database_disk_before']['available_bytes'] >= report['required_database_disk_bytes'])
        if diagnostic is not None:report['diagnostic_before'] = diagnostic()
        if profile == 'local-dev':
            drain()
            report['warmup_baseline'] = snapshot(full=True)
        warmup_metrics_before = {role:metrics(role) for role in APPLICATIONS}
        if profile == 'local-dev':report['warmup_metrics_before'] = warmup_metrics_before
        report['phase'] = 'warmup'
        save()
        report['warmup'] = load(report['warmup_seconds'], False)
        warmup = report['warmup']
        target = qps * report['warmup_seconds']
        warmup_checks = {'writes': warmup['target_qps'] == qps and warmup['target'] == target
                          and warmup['window_seconds'] == report['warmup_seconds'] and warmup['written_in_window'] == target}
        if profile == 'local-dev':
            warmup_checks.update({k: v for k, v in local_load_checks(warmup, target).items()
                                  if k not in ('auction_availability', 'minute_availability')})
        else:
            warmup_checks['outcomes'] = (not warmup['transport_errors'] and warmup['outcomes'].get('accepted', 0) > 0
                                        and set(warmup['outcomes']) <= {'accepted', 'no_fill'})
        if profile == 'local-dev' or sustained:
            last = warmup['billable']['minutes'][-1]
            minimum = 99 if profile == 'local-dev' else 100
            warmup_checks['last_minute'] = (last['sdk']['count'] > 0 and last['sdk']['p99_ms'] <= 100
                and last['outcomes'].get('accepted', 0)*100 >= last['sdk']['count']*minimum)
        warmup_metrics_after = {role: metrics(role) for role in APPLICATIONS}
        report['warmup_component_deltas'] = component_errors(warmup_metrics_before, warmup_metrics_after)
        warmup_checks['components'] = not component_errors(warmup_metrics_before, warmup_metrics_after, profile, target)
        if viewability:
            warmup_checks.update(view_checks(warmup, warmup_metrics_before['ssp'], warmup_metrics_after['ssp']))
        report['warmup_checks'] = warmup_checks
        drain()
        report['baseline'] = snapshot(full=True)
        require(not any(report['baseline'][k] for k in ('budget_errors', 'underflow', 'budget_spent_errors')))
        if profile == 'local-dev':
            accepted = warmup['outcomes'].get('accepted',0)
            require(all(report['baseline'][key]-report['warmup_baseline'][key] == accepted*(fixture['amount_micros'] if key.endswith('micros') else 1)
                        for key in ('payable_count','payable_micros','spend_count','spend_micros')))
        require(report['baseline']['budget_accounts'] and all(a['limit']-a['spent']-a['leased'] >= qps*duration*fixture['amount_micros'] for a in report['baseline']['budget_accounts']))
        report['metrics_before'] = {role: metrics(role) for role in APPLICATIONS}
        report['containers_before'] = states()
        report['phase'] = 'measuring'
        save()
        report['load'] = load(duration, True)
        report['window_completed'] = report['load']['window_seconds'] == duration
        if diagnostic is not None:
            try:
                report['diagnostic_after'] = diagnostic()
            except Exception as error:
                report['diagnostic_after_error_type'] = type(error).__name__
        report['phase'] = 'draining'
        save()
        report['drain_seconds'] = drain(final=True)
        report['final'] = snapshot(full=True)
        report['metrics_after'] = {role: metrics(role) for role in APPLICATIONS}
        report['component_error_totals'] = component_errors(report['metrics_before'], report['metrics_after'])
        report['containers_after'] = states()
        report['checks'] = checks(report, fixture['amount_micros'])
        if viewability:
            report['checks'].update(view_checks(report['load'], report['metrics_before']['ssp'], report['metrics_after']['ssp']))
            report['checks']['view_warmup'] = all(warmup_checks[k] for k in warmup_checks if k.startswith('view_'))
        report['failed_checks'] = [key for key, passed in report['checks'].items() if not passed]
        if report['failed_checks']:
            print('Observation complete; failed checks: ' + ', '.join(report['failed_checks']), flush=True)
            raise RuntimeError('shared capacity final checks failed: ' + ', '.join(report['failed_checks']))
        summary = public_summary(report | {'passed': True})
        report['passed'] = True
        report['phase'] = 'passed'
        return summary
    finally:
        if not report['passed']:
            report['phase'] = 'failed'
            if diagnostic is not None and 'error_diagnostic' not in report:
                try:report['error_diagnostic'] = diagnostic()
                except Exception as error:report['diagnostic_error_type'] = type(error).__name__
            if 'error_metrics' not in report:
                try:report['error_metrics'] = {role: metrics(role) for role in APPLICATIONS}
                except Exception as error:report['error_metrics_error_type'] = type(error).__name__
            if 'final' not in report:
                try:
                    report['partial_final'] = snapshot(full=True)
                except Exception as error:
                    report['partial_final_error_type'] = type(error).__name__
        report['finished_at'] = stamp()
        save()
