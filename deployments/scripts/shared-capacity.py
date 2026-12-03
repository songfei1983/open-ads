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


def require(condition):
    if not condition:
        raise RuntimeError('shared capacity acceptance failed')


def stamp():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def size(value):
    match = re.fullmatch(r'([0-9.]+)\s*(B|kB|MB|GB|TB|KiB|MiB|GiB|TiB)', value.strip())
    require(match is not None)
    factors = {'B': 1, 'kB': 1000, 'MB': 1000**2, 'GB': 1000**3, 'TB': 1000**4,
               'KiB': 1024, 'MiB': 1024**2, 'GiB': 1024**3, 'TiB': 1024**4}
    return float(match[1]) * factors[match[2]]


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


def checks(report, amount):
    target = 300 * report['duration_seconds']
    load = report['load']
    base = dict(report, metrics_before={'8080': report['metrics_before']['ssp']},
                metrics_after={'8080': report['metrics_after']['ssp']})
    result = soak.check_result(base, target, amount)
    samples = report['samples']
    elapsed = [s['elapsed_seconds'] for s in samples]
    minutes = load['billable']['minutes']
    result.update({
        'declared_window': load['window_seconds'] == report['duration_seconds'] and load['target_qps'] == 300 and load['target'] == target,
        'no_schedule_loss': load['not_sent'] == load['written_after_window'] == load['not_written'] == load['missed_schedule'] == load['concurrency_limited'] == 0,
        'complete_operation_latency': load['p95_ms'] <= 100 and load['p99_ms'] <= 100,
        'minute_coverage': len(minutes) == math.ceil(report['duration_seconds'] / 60) and all(m['sdk']['count'] > 0 for m in minutes),
        'sample_coverage': len(samples) >= max(2, report['duration_seconds'] // 30) and elapsed[0] <= min(15, report['duration_seconds']/2)
                           and report['duration_seconds'] - elapsed[-1] <= min(30, report['duration_seconds']/2)
                           and all(0 < b-a <= 30 for a, b in zip(elapsed, elapsed[1:])),
        'steady_outbox': all(s['database']['pending'] <= 600 and s['database']['oldest_pending_seconds'] <= 5 for s in samples),
        'memory_boundary': all(c['memory_percent'] < 95 for s in samples for c in s['containers'].values()),
        'stable_containers': report['containers_before'] == report['containers_after'] and all(v['running'] and not v['oom_killed'] for v in report['containers_after'].values()),
        'all_containers_sampled': set(report['containers_before']) == set(ROLES) and all(set(s['containers']) == set(ROLES) for s in samples),
        'drain_deadline': report['drain_seconds'] <= 60,
        'both_bidders': all(report['metrics_after'][svc]['open_ads_dsp_decision_duration_seconds_count'] - report['metrics_before'][svc]['open_ads_dsp_decision_duration_seconds_count'] == target for svc in ('dspa', 'dspb')),
        'real_fanout': report['metrics_after']['ssp']['open_ads_ssp_dsp_calls_total'] - report['metrics_before']['ssp']['open_ads_ssp_dsp_calls_total'] == 2 * target,
        'no_component_errors': all(report['metrics_after'][svc]['open_ads_http_errors_total'] == report['metrics_before'][svc]['open_ads_http_errors_total'] for svc in APPLICATIONS)
                               and all(report['metrics_after'][svc]['open_ads_dsp_decision_errors_total'] == report['metrics_before'][svc]['open_ads_dsp_decision_errors_total'] for svc in ('dspa', 'dspb')),
        'all_notices_delivered': report['metrics_after']['ssp']['open_ads_ssp_notices_failed_total'] == report['metrics_before']['ssp']['open_ads_ssp_notices_failed_total'],
    })
    return result


def component_errors(before, after):
    result = {}
    for role in APPLICATIONS:
        keys = ['open_ads_http_errors_total']
        if role == 'ssp':
            keys += ['open_ads_ssp_dsp_errors_total','open_ads_ssp_dsp_timeouts_total','open_ads_ssp_notices_failed_total']
        elif role in ('dspa','dspb'):
            keys += ['open_ads_dsp_decision_errors_total','open_ads_dsp_decision_timeouts_total']
        changed = {key:after[role][key]-before[role][key] for key in keys if after[role][key] != before[role][key]}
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
    target = 300 * report['duration_seconds']
    result = {'revision': report['revision'], 'duration_seconds': report['duration_seconds'], 'qps': 300,
              'warmup_seconds': report['warmup_seconds'], 'primary_writes': load['written_in_window'],
              'accepted_impressions': load['outcomes']['accepted'], 'impression_writes': load['billable']['impression_written'],
              'impression_writes_after_primary_window': load['billable']['impression_written_after_window'],
              'both_ledger_deltas': target, 'both_ledger_micros_delta': target * report['amount_micros'],
              'sdk_p95_ms': load['billable']['sdk']['p95_ms'], 'sdk_p99_ms': load['billable']['sdk']['p99_ms'],
              'operation_p95_ms': load['p95_ms'], 'operation_p99_ms': load['p99_ms'],
              'sample_count': len(samples), 'drain_seconds': report['drain_seconds'],
              'max_pending': max(s['database']['pending'] for s in samples),
              'max_oldest_pending_seconds': max(s['database']['oldest_pending_seconds'] for s in samples),
              'all_checks_passed': True, 'resources': {}, 'runtime': {},
              'notice_routing': report['notice_routing'], 'database_pools': {},
              'host': {key: report['host'][key] for key in ('loader_system', 'loader_architecture', 'docker_cpus', 'docker_memory_bytes')},
              'minutes': [{'minute': int(m['minute']), 'accepted': int(m['outcomes']['accepted']),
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


def measure(root, revision, fixture, sender, environment, containers, metrics, sql, duration, routing, diagnostic=None):
    report = {'revision': revision, 'duration_seconds': duration, 'warmup_seconds': 120 if duration == 1800 else 5,
              'amount_micros': fixture['amount_micros'], 'passed': False, 'phase': 'preparing',
              'samples': [], 'sample_errors': [], 'started_at': stamp(), 'notice_routing': routing}
    path = root / 'capacity-report.json'

    def save():
        temporary = root / 'capacity-report.tmp'
        temporary.write_text(json.dumps(report, indent=2) + '\n')
        temporary.replace(path)

    def snapshot(full=False):
        database = SimpleNamespace(sql=lambda query: sql(query, timeout=60 if full else 8))
        return soak.database_snapshot(database, fixture, '00000000000000000000000000000001', full=full)

    def drain():
        started = time.monotonic()
        while True:
            state = snapshot()
            if state['pending'] == 0:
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
                '-billable', '-qps', '300', '-duration', f'{seconds}s'], env=environment, stdout=stream, stderr=log, start_new_session=True)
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
                        changed = component_errors(report['metrics_before'],service_metrics)
                        if changed:
                            report['triggered_component_errors'] = changed
                            report['error_observed_at'] = stamp()
                            report['error_metrics'] = service_metrics
                            if diagnostic is not None:
                                try:report['error_diagnostic'] = diagnostic()
                                except Exception as error:report['diagnostic_error_type'] = type(error).__name__
                            try:
                                diagnostic = sql('SHOW ENGINE INNODB STATUS; SELECT trx_id,trx_state,trx_started,trx_wait_started,trx_mysql_thread_id,trx_rows_locked,trx_query FROM information_schema.INNODB_TRX; SELECT * FROM information_schema.INNODB_LOCK_WAITS;',timeout=8)
                                (root/'database-diagnostic.txt').write_text(diagnostic)
                                report['database_diagnostic_captured'] = True
                            except Exception as error:
                                report['database_diagnostic_captured'] = False
                                report['database_diagnostic_error_type'] = type(error).__name__
                            raise RuntimeError('component zero-error acceptance already failed')
                        resources = observe('containers', lambda: container_stats(subprocess.check_output([
                            'docker', 'stats', '--no-stream', '--format', '{{json .}}', *containers.values()], text=True, timeout=8), containers))
                        state = observe('database', snapshot)
                        loader = None
                        if process.poll() is None:
                            observation = subprocess.run(['ps', '-p', str(process.pid), '-o', 'pcpu=,rss='], capture_output=True, text=True, timeout=2)
                            require(observation.returncode == 0 or process.poll() is not None)
                            if observation.returncode == 0:
                                raw = observation.stdout.split()
                                loader = {'cpu_percent': float(raw[0]), 'rss_bytes': int(raw[1])*1024}
                        report['samples'].append({'at': stamp(), 'elapsed_seconds': tick-started, 'metrics': service_metrics,
                            'database': state, 'containers': resources, 'loader': loader,
                            'sampling_seconds': time.monotonic()-tick, 'observation_intervals': intervals})
                        if state['budget_errors'] or state['underflow'] or any(v['memory_percent'] >= 95 for v in resources.values()):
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
        if diagnostic is not None:report['diagnostic_before'] = diagnostic()
        report['phase'] = 'warmup'
        save()
        report['warmup'] = load(report['warmup_seconds'], False)
        require(report['warmup']['written_in_window'] == 300*report['warmup_seconds'] and not report['warmup']['transport_errors'])
        require(report['warmup']['outcomes'].get('accepted', 0) > 0 and set(report['warmup']['outcomes']) <= {'accepted', 'no_fill'})
        if duration == 1800:
            last = report['warmup']['billable']['minutes'][-1]
            require(last['sdk']['count'] > 0 and last['outcomes'] == {'accepted': last['sdk']['count']} and last['sdk']['p99_ms'] <= 100)
        drain()
        report['baseline'] = snapshot(full=True)
        require(report['baseline']['budget_accounts'] and all(a['limit']-a['spent']-a['leased'] >= 300*duration*fixture['amount_micros'] for a in report['baseline']['budget_accounts']))
        report['metrics_before'] = {role: metrics(role) for role in APPLICATIONS}
        report['containers_before'] = states()
        report['phase'] = 'measuring'
        save()
        report['load'] = load(duration, True)
        if diagnostic is not None:report['diagnostic_after'] = diagnostic()
        report['phase'] = 'draining'
        save()
        report['drain_seconds'] = drain()
        report['final'] = snapshot(full=True)
        report['metrics_after'] = {role: metrics(role) for role in APPLICATIONS}
        report['containers_after'] = states()
        report['checks'] = checks(report, fixture['amount_micros'])
        require(all(report['checks'].values()))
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
            try:
                report['partial_final'] = snapshot(full=True)
            except Exception as error:
                report['partial_final_error_type'] = type(error).__name__
        report['finished_at'] = stamp()
        save()
