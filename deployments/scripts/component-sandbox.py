#!/usr/bin/env python3
"""Run all twelve 300 QPS component scenarios using an immutable Linux release."""
import argparse
import importlib.util
import json
import math
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import time
import urllib.request

import component_latency

REPO = Path(__file__).resolve().parents[2]
SCENARIOS = component_latency.SCENARIOS


def capture_query_diagnostics(root, container, traced=False):
    # Collect only after measurement; retain no raw queries or subject tokens.
    queries = ['SYSTEM FLUSH LOGS', """SELECT query_start_time AS second,
        if(position(query, 'FROM dmp_snapshot_publication') > 0, 'publication', 'membership') AS kind,
        count() AS queries, quantileExact(0.5)(query_duration_ms) AS p50_ms,
        quantileExact(0.99)(query_duration_ms) AS p99_ms, max(query_duration_ms) AS max_ms,
        uniqExact(port) AS client_ports, sum(read_rows) AS read_rows,
        max(length(thread_ids)) AS max_threads_used,
        sum(ProfileEvents['UserTimeMicroseconds']) AS user_cpu_us,
        sum(ProfileEvents['SystemTimeMicroseconds']) AS system_cpu_us,
        sum(ProfileEvents['OSCPUWaitMicroseconds']) AS cpu_wait_us
        FROM system.query_log WHERE type='QueryFinish' AND is_initial_query=1
          AND query_start_time >= now() - INTERVAL 15 MINUTE
          AND query NOT LIKE '%system.query_log%'
          AND (position(query, 'FROM dmp_snapshot_publication') > 0
               OR position(query, 'FROM dmp_membership_snapshot') > 0)
        GROUP BY second, kind ORDER BY second, kind FORMAT JSONEachRow"""]
    if traced:
        queries.append("""SELECT query_id, query_start_time_microseconds, event_time_microseconds,
            query_duration_ms, read_rows, length(thread_ids) AS distinct_threads,
            ProfileEvents['UserTimeMicroseconds'] AS user_cpu_us,
            ProfileEvents['SystemTimeMicroseconds'] AS system_cpu_us,
            ProfileEvents['OSCPUWaitMicroseconds'] AS cpu_wait_us
            FROM system.query_log WHERE type='QueryFinish' AND is_initial_query=1
              AND query_start_time >= now() - INTERVAL 15 MINUTE
              AND match(query_id, '^[0-9a-f-]{36}-(publication|membership)$')
            ORDER BY query_start_time_microseconds FORMAT JSONEachRow""")
    with (root / 'clickhouse-query-diagnostics.log').open('wb') as output:
        for query in queries:
            try:
                subprocess.run(['docker', 'exec', container, 'clickhouse-client', '--query', query],
                               stdout=output, stderr=subprocess.STDOUT, timeout=30, check=False)
            except (OSError, subprocess.TimeoutExpired):
                output.write(b'\nQuery diagnostics unavailable\n')


def prepare_fanout(environment):
    # A second property must not reuse the tenant's unique site external_id.
    fanout_env = environment | {'FILLED_PATH_SITE_DOMAIN': environment['FILLED_PATH_SITE_DOMAIN'].removesuffix('.test') + '-fanout.test'}
    subprocess.run(['bash', str(REPO / 'ssp/scripts/filled-path.sh')], cwd=REPO, env=fanout_env, check=True, timeout=150)
    request = urllib.request.Request('http://127.0.0.1:8080/admin/v1/dsp-endpoints',
                                     headers={'Authorization': 'Bearer ' + environment['SSP_ADMIN_TOKEN']})
    with urllib.request.urlopen(request, timeout=10) as response:
        endpoints = json.load(response)
    if len(endpoints) != 2:
        raise RuntimeError('fanout requires exactly two endpoints')
    for endpoint in endpoints:
        request = urllib.request.Request('http://127.0.0.1:8081/admin/v1/ssp/creative-registry/sync',
            data=json.dumps({'dsp_endpoint_id': endpoint['id']}).encode(),
            headers={'Authorization': 'Bearer ' + environment['DSP_ADMIN_TOKEN'], 'Content-Type': 'application/json'})
        with urllib.request.urlopen(request, timeout=10) as response:
            if json.load(response)['accepted_count'] < 1:
                raise RuntimeError('fanout endpoint has no accepted creatives')
        request = urllib.request.Request(
            f'http://127.0.0.1:8080/admin/v1/dsp-endpoints/{endpoint["id"]}/creative-whitelist',
            headers={'Authorization': 'Bearer ' + environment['SSP_ADMIN_TOKEN']})
        with urllib.request.urlopen(request, timeout=10) as response:
            whitelist = json.load(response).get('whitelist', [])
        for entry in whitelist:
            if entry.get('review_state') != 'pending':
                continue
            request = urllib.request.Request(
                f'http://127.0.0.1:8080/admin/v1/dsp-endpoints/{endpoint["id"]}/creative-reviews/{entry["creative_id"]}',
                data=json.dumps({'decision': 'approve', 'reviewer': 'component-sandbox',
                                 'note': 'automated local sandbox approval'}).encode(),
                headers={'Authorization': 'Bearer ' + environment['SSP_ADMIN_TOKEN'],
                         'Content-Type': 'application/json'})
            with urllib.request.urlopen(request, timeout=10) as response:
                json.load(response)
    time.sleep(2)  # Allow both one-second SSP manifest polls before the measured window.


def warmup(root, fixture, app, scenario):
    raw = subprocess.check_output(['docker', 'exec', app, '/probe/warmup-sender',
        '-placement', fixture['placement'], '-origin', fixture['origin'], '-qps', '300', '-duration', '5s'], timeout=30)
    result = json.loads(raw)
    (root / (scenario + '-warmup.json')).write_bytes(raw)
    if (result['written_in_window'] != 1500 or result['transport_errors']
            or not result['outcomes'].get('filled') or set(result['outcomes']) - {'filled', 'no_fill'}):
        raise RuntimeError('component warmup did not establish a healthy filled path')
    return {'seconds': 5, 'written_in_window': result['written_in_window'],
            'filled': result['outcomes'].get('filled', 0), 'no_fill': result['outcomes'].get('no_fill', 0)}


def summarize(report, revision, profile='standard', diagnostic=False):
    if (report['status'] not in (('passed','failed') if diagnostic else ('passed',)) or report['revision'] != revision
            or report['target_qps'] != 300 or report['duration_seconds'] != 20
            or not report['checks'] or any(value is not True and not (diagnostic and key in ('component_p95','component_p99','p95_p99'))
                                         for key,value in report['checks'].items())):
        raise RuntimeError('component report did not pass fixed candidate checks')
    if diagnostic and (any(type(value) is not bool for value in report['checks'].values())
                       or (report['status']=='failed' and all(report['checks'].values()))):
        raise RuntimeError('diagnostic cannot ignore an unclassified failure')
    load = report['load']
    if load['written_in_window'] != 6000:
        raise RuntimeError('component did not write 6000 requests in the window')
    thresholds = component_latency.limits(report['scenario'], profile)
    if profile != 'standard' and any(report.get('component_'+key.replace('_ms','_limit_ms'))!=value for key,value in thresholds.items()):
        raise RuntimeError('component report latency limits differ from selected profile')
    values = {key: float(load[key]) for key in thresholds}
    if (not all(math.isfinite(value) and 0 <= value for value in values.values())
            or values['p95_ms'] > values['p99_ms']):
        raise RuntimeError('invalid component latency')
    passed = all(value <= thresholds[key] for key,value in values.items()) and all(report['checks'].values())
    if not diagnostic and not passed:raise RuntimeError('component latency exceeds selected profile')
    # Explicit scalar selection keeps credentials, subject IDs and arbitrary child fields out.
    return {'passed': passed, 'written_in_window': 6000,
            **values, 'p95_limit_ms': thresholds['p95_ms'], 'p99_limit_ms': thresholds['p99_ms'],
            'all_checks_passed': passed, **({'diagnostic':True,'semantic_checks_passed':True} if diagnostic else {})}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--release', type=Path, required=True)
    parser.add_argument('--label', required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--latency-profile', choices=component_latency.PROFILES, default='standard')
    parser.add_argument('--resolve-diagnostic',action='store_true',help='DEBUG stage traces; seven diagnostic windows, never formal acceptance')
    args = parser.parse_args()
    if not re.fullmatch('[a-z0-9-]{1,25}', args.label):
        parser.error('invalid label')
    os.umask(0o077)
    args.output.mkdir(mode=0o700, parents=True, exist_ok=False)
    root = args.output.resolve()
    spec = importlib.util.spec_from_file_location('guard', REPO / 'deployments/scripts/check-release.py')
    guard = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(guard)
    manifest = guard.verify_release(args.release, 'shared')
    base = 'openads-i9-components-' + args.label
    compose = ['docker', 'compose', '-p', base, '-f', str(REPO / 'deployments/docker-compose.yml')]
    report = {'revision': manifest['revision'], 'passed': False, 'scenarios': {},
              'component_latency_profile': args.latency_profile}
    if args.resolve_diagnostic:report.update(diagnostic=True,diagnostic_completed=False)
    owned = []

    def run(arguments, **kwargs):
        return subprocess.check_output([str(a) for a in arguments], **kwargs)

    def wait(arguments):
        for _ in range(160):
            if subprocess.run(arguments, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0:
                return
            time.sleep(.5)
        raise RuntimeError('component sandbox readiness deadline exceeded')

    try:
        if run(['docker', 'ps', '-aq', '--filter', 'label=com.docker.compose.project=' + base]).strip():
            raise RuntimeError('sandbox label is already in use')
        architecture = run(['docker', 'info', '--format', '{{.Architecture}}'], text=True).strip()
        arch = {'aarch64': 'arm64', 'arm64': 'arm64', 'x86_64': 'amd64', 'amd64': 'amd64'}.get(architecture)
        if manifest['target'] != 'linux/' + str(arch):
            raise RuntimeError('component sandbox requires native release architecture')
        expanded = root / 'release'
        expanded.mkdir()
        with tarfile.open(args.release / 'release.tar.gz') as archive:
            archive.extractall(expanded, filter='data')
        config = json.loads(run(compose + ['config', '--format', 'json']))['services']
        tokens = {f'{s.upper()}_ADMIN_TOKEN': config[s]['environment'][f'{s.upper()}_ADMIN_TOKEN'] for s in ('ssp', 'dsp', 'dmp')}
        tokens['DMP_INTERNAL_TOKEN'] = config['dmp']['environment']['DMP_INTERNAL_TOKEN']
        for service in ('mariadb', 'valkey', 'clickhouse'):
            name = base + '-' + service
            extra = config[service]['command']+['--latency-monitor-threshold','1'] if args.resolve_diagnostic and service=='valkey' else []
            run(compose + ['run', '-d', '--no-deps', '--name', name, service]+extra)
            owned.append(name)
        wait(['docker', 'exec', base + '-mariadb', 'sh', '-c', 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NBe "SELECT COUNT(*) FROM dsp_db.tenant"'])
        wait(['docker', 'exec', base + '-clickhouse', 'clickhouse-client', '--query', 'SELECT COUNT(*) FROM dmp.dmp_snapshot_import'])
        app = base + '-app'
        (root / 'assets').mkdir()
        run(['docker', 'run', '--rm', '-d', '--name', app, '--user', f'{os.getuid()}:{os.getgid()}',
             '--network', base + '_default', '-v', str(root) + ':/probe',
             '-p', '127.0.0.1:8080:8080', '-p', '127.0.0.1:8081:8081', '-p', '127.0.0.1:8082:8082',
             '--entrypoint', '/bin/sh', 'valkey/valkey:7.2-alpine', '-c', 'sleep 7200'])
        owned.append(app)
        for service in ('dmp', 'dsp', 'ssp'):
            env = config[service]['environment'] | {
                'SSP_DB_HOST': base + '-mariadb', 'DSP_DB_HOST': base + '-mariadb',
                'CLICKHOUSE_ADDR': base + '-clickhouse:9000', 'VALKEY_ADDR': base + '-valkey:6379',
                'DSP_VALKEY_ADDR': base + '-valkey:6379', 'DSP_URL': 'http://127.0.0.1:8081',
                'DMP_URL': 'http://127.0.0.1:8082', 'DSP_BASE_NOTICE_URL': 'http://127.0.0.1:8081',
                'SSP_INTERNAL_URL': 'http://127.0.0.1:8080', 'OPENADS_ASSET_STORE_ROOT': '/probe/assets',
                'DSP_SETTLEMENT_CACHE_EPOCH': base}
            if args.resolve_diagnostic and service=='dmp':env['LOG_LEVEL']='DEBUG'
            flags = [arg for key, value in env.items() for arg in ('-e', f'{key}={value}')]
            run(['docker', 'exec', '-d', *flags, app, '/bin/sh', '-c', f'/probe/release/bin/{service} >/probe/{service}.log 2>&1'])
        for port in (8080, 8081, 8082):
            wait(['curl', '-fsS', f'http://127.0.0.1:{port}/healthz'])
        fixture = root / 'fixture.json'
        environment = os.environ | tokens | {'OPENADS_GATE_REVISION': manifest['revision'],
            'FILLED_PATH_FIXTURE_FILE': str(fixture), 'FILLED_PATH_SITE_DOMAIN': base + '.test',
            'FILLED_PATH_DAILY_BUDGET_MICROS': '10000000000', 'FILLED_PATH_LIFETIME_BUDGET_MICROS': '100000000000'}
        subprocess.run(['bash', str(REPO / 'ssp/scripts/filled-path.sh')], cwd=REPO, env=environment, check=True, timeout=150)
        subprocess.run(['go', 'build', '-o', str(root / 'warmup-sender'), './ssp/scripts/sdk-load'], cwd=REPO,
                       env=os.environ | {'GOOS': 'linux', 'GOARCH': arch, 'CGO_ENABLED': '0'}, check=True)
        report['warmups'] = {}
        scenarios = SCENARIOS[:7] if args.resolve_diagnostic else SCENARIOS
        for scenario in scenarios:
            if scenario == 'fanout':
                prepare_fanout(environment)
            if scenario in ('sdk', 'fanout'):
                report['warmups'][scenario] = warmup(root, json.loads(fixture.read_text()), app, scenario)
            path = root / (scenario + '.json')
            thresholds = component_latency.limits(scenario, args.latency_profile)
            execution = subprocess.run([sys.executable, str(REPO / 'ssp/scripts/release-load.py'), scenario,
                            '--fixture', str(fixture), '--mariadb-container', base + '-mariadb',
                            '--load-container', app, '--duration', '20',
                            '--max-p95-ms', str(thresholds['p95_ms']), '--max-p99-ms', str(thresholds['p99_ms']), '--report', str(path)],
                           cwd=REPO, env=environment, check=not args.resolve_diagnostic)
            child = json.loads(path.read_text())
            if execution.returncode and child.get('status') != 'failed':
                raise RuntimeError('component exit status contradicts report')
            if child['scenario'] != scenario:
                raise RuntimeError('wrong component scenario report')
            report['scenarios'][scenario] = summarize(child, manifest['revision'], args.latency_profile, args.resolve_diagnostic)
            (root / 'report.json').write_text(json.dumps(report, indent=2) + '\n')
        if args.resolve_diagnostic:report['diagnostic_completed']=True
        else:report['passed'] = True
    finally:
        (root / 'report.json').write_text(json.dumps(report, indent=2) + '\n')
        if base + '-clickhouse' in owned:
            capture_query_diagnostics(root, base + '-clickhouse',args.resolve_diagnostic)
        if args.resolve_diagnostic:
            for name in owned:
                with (root/(name+'.container.log')).open('wb') as log:
                    try:subprocess.run(['docker','logs','--timestamps',name],stdout=log,stderr=subprocess.STDOUT,timeout=30,check=False)
                    except (OSError,subprocess.TimeoutExpired):log.write(b'\nContainer diagnostics unavailable\n')
            if base+'-valkey' in owned:
                script='task_secret=$(awk \'$1=="user" && $2=="dsp" {for(i=1;i<=NF;i++) if(substr($i,1,1)==">") print substr($i,2)}\' /etc/valkey/users.acl); export REDISCLI_AUTH="$task_secret"; exec valkey-cli --user dsp INFO all'
                with (root/'valkey-info.log').open('wb') as log:
                    try:subprocess.run(['docker','exec',base+'-valkey','sh','-c',script],stdout=log,stderr=subprocess.STDOUT,timeout=10,check=False)
                    except (OSError,subprocess.TimeoutExpired):log.write(b'\nValkey diagnostics unavailable\n')
        for name in reversed(owned):
            subprocess.run(['docker', 'rm', '-f', name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return 0


if __name__ == '__main__':
    sys.exit(main())
