"""Read-only local Open Ads monitoring and capacity report viewer."""
import argparse
import concurrent.futures
import http.client
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import math
from pathlib import Path
import re
import subprocess
import time

HERE = Path(__file__).resolve().parent
SERVICES = {'SSP': 8080, 'DSP': 8081, 'DMP': 8082}
KEYS = ('http_requests_total', 'http_errors_total', 'http_request_duration_seconds_sum',
        'http_request_duration_seconds_count', 'go_heap_alloc_bytes', 'go_goroutines',
        'ssp_notices_failed_total', 'ssp_dsp_timeouts_total', 'dsp_db_in_use_connections',
        'dsp_db_max_open_connections', 'dsp_db_waits_total', 'dsp_db_wait_seconds_total')


def number(value):
    return value if type(value) in (int, float) and math.isfinite(value) else None


def scrape(port):
    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=1.5)
    try:
        conn.request('GET', '/metrics')
        response = conn.getresponse()
        if response.status != 200:
            return None
        fields = {}
        for line in response.read(256 * 1024).decode().splitlines():
            parts = line.split()
            if len(parts) == 2 and parts[0].startswith('open_ads_'):
                key = parts[0][9:]
                if key in KEYS:
                    fields[key] = number(float(parts[1]))
        return fields if fields.get('http_requests_total') is not None else None
    except (OSError, ValueError, http.client.HTTPException):
        return None
    finally:
        conn.close()


def docker_stats():
    try:
        output = subprocess.check_output(['docker', 'stats', '--no-stream', '--format',
            '{{.Name}} {{.CPUPerc}} {{.MemUsage}}'],
            timeout=5, stderr=subprocess.DEVNULL, text=True)
        result = {}
        for line in output.splitlines():
            name, _, stats = line.partition(' ')
            if name in ('open-ads-mariadb', 'open-ads-valkey', 'open-ads-clickhouse') and re.fullmatch(r'[0-9.%A-Za-z /]+', stats):
                result[name[9:]] = stats
        return result
    except (OSError, subprocess.SubprocessError):
        return {}


def series(d):
    rows = []
    prev = d.get('metrics_before', {})
    previous_time = None
    for sample in d.get('samples', []):
        current = sample['metrics']
        def delta(role, key):
            a = prev.get(role, {}).get('open_ads_' + key)
            b = current.get(role, {}).get('open_ads_' + key)
            return b-a if number(a) is not None and number(b) is not None and b >= a else None
        db = sample['database']
        row = {'t': round(sample['elapsed_seconds'], 2), 'pending': db['pending'],
               'oldest': db['oldest_pending_seconds'], 'notices': delta('ssp', 'ssp_notices_failed_total'),
               'timeouts': delta('ssp', 'ssp_dsp_timeouts_total')}
        for role in ('dspa', 'dspb'):
            row[role] = delta(role, 'dsp_db_waits_total')
        for role in ('mariadb', 'postgres', 'valkey', 'clickhouse'):
            stats = sample['containers'].get(role)
            if stats:
                row[role] = round(stats['memory_usage_bytes']/1048576, 1)
                row[role+'_cpu'] = stats['cpu_percent']
        point = {k: number(v) for k, v in row.items()}
        point['services'] = []
        elapsed = row['t'] - previous_time if previous_time is not None else 0
        for role in ('ssp','dspa','dspb','dmp'):
            requests = delta(role, 'http_requests_total')
            seconds = delta(role, 'http_request_duration_seconds_sum')
            count = delta(role, 'http_request_duration_seconds_count')
            heap = number(current.get(role, {}).get('open_ads_go_heap_alloc_bytes'))
            point['services'].append([
                round(requests / elapsed, 2) if elapsed > 0 and requests is not None else None,
                round(1000 * seconds / count, 3) if count and seconds is not None else None,
                round(heap/1048576, 2) if heap is not None else None,
                delta(role, 'http_errors_total')])
        previous_time = row['t']
        rows.append(point)
        prev = current
    return rows


def capacity(path):
    d = json.loads(path.read_bytes())
    if d.get('phase') not in ('preparing','warmup','measuring','draining','passed','failed'):
        raise ValueError('invalid capacity report')
    load = d.get('load', {})
    base, end = d.get('baseline', {}), d.get('final', d.get('partial_final', {}))
    ledger = {k: end[k]-base[k] for k in ('payable_count','spend_count','payable_micros','spend_micros')
              if k in base and k in end}
    rows = series(d)
    totals = d.get('component_error_totals', {}).get('ssp', {})
    failures = [k for k, ok in d.get('checks', {}).items() if ok is False and re.fullmatch('[a-z0-9_]+', k)]
    return dict(phase=d['phase'], duration=number(d['duration_seconds']), samples=rows,
                qps=number(load.get('target_qps', d.get('warmup', {}).get('target_qps'))),
                passed=d.get('passed') is True, failed_checks=failures,
                written=number(load.get('written_in_window')), accepted=number(load.get('outcomes', {}).get('accepted')),
                sdk_p99_ms=number(load.get('billable', {}).get('sdk', {}).get('p99_ms')),
                operation_p99_ms=number(load.get('p99_ms')), drain_seconds=number(d.get('drain_seconds')),
                pending_max=max((s['pending'] for s in rows), default=None),
                notices=number(totals.get('open_ads_ssp_notices_failed_total',0)) if 'component_error_totals' in d else None,
                ledger={k: number(v) for k,v in ledger.items()}, partial='final' not in d,
                revision=d['revision'][:8] if re.fullmatch('[a-f0-9]{40}',d.get('revision','')) else '',
                minutes=[[number(m['sdk']['p99_ms']),number(m['operation']['p99_ms'])]
                         for m in load.get('billable',{}).get('minutes',[])])


def payload(paths, components=None):
    archive = json.loads((HERE.parent/'docs/local-middleware-results.json').read_bytes())
    traces = json.loads((HERE/'traces.json').read_bytes())
    runs = []
    for key, item in archive['shared'].items():
        if traces[key]['sha256'] != item['sha256']:
            raise ValueError('trace/report mismatch')
        runs.append(dict(item, label=key, phase='passed' if item['passed'] else 'failed',
                         samples=traces[key]['samples'], minutes=traces[key]['minutes'],
                         notices=item['errors'].get('ssp',{}).get('open_ads_ssp_notices_failed_total',0),
                         accepted=item['outcomes'].get('accepted', 0)))
    for index, path in enumerate(paths, 1):
        try:
            runs.append(dict(capacity(path), label=f'报告 {index}'))
        except (OSError, ValueError, KeyError, TypeError, AttributeError, OverflowError):
            runs.append(dict(label=f'报告 {index}',phase='unavailable',samples=[],ledger={},minutes=[]))
    source = archive['components']
    if components:
        try:
            source = json.loads(components.read_bytes())
            if not isinstance(source, dict) or not isinstance(source.get('scenarios'), dict):
                source = {}
        except (OSError, ValueError):
            source = {}
    scenarios = {}
    for name in archive['components']['scenarios']:
        entry = source.get('scenarios', {}).get(name)
        if isinstance(entry, dict):
            scenarios[name] = {k:number(entry.get(k)) for k in
                ('written_in_window','p95_ms','p99_ms','p95_limit_ms','p99_limit_ms')}
            scenarios[name]['passed'] = entry.get('passed') is True
    profile = source.get('component_latency_profile')
    return {'runs':runs, 'components':scenarios, 'external':bool(components),
            'componentProfile':profile if profile in ('standard','dmp-relaxed') else '待确认',
            'componentPassed':source.get('passed') is True and len(scenarios) == 12}


def json_bytes(obj):
    return json.dumps(obj, ensure_ascii=False, allow_nan=False, separators=(',',':')).replace('<',r'\u003c').encode()


def page(paths, live, components=None):
    template = (HERE/'dashboard.html').read_bytes()
    marker = b'/*DATA*/ null'
    if template.count(marker) != 1:
        raise ValueError('dashboard template missing data marker')
    return template.replace(marker, json_bytes(dict(payload(paths,components),live=live)))


def serve(args):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            if self.headers.get('Host') not in (f'127.0.0.1:{args.port}', f'localhost:{args.port}'):
                return self.send_error(403)
            if self.path == '/':
                data, mime = page(args.report, True, args.components), 'text/html'
            elif self.path == '/reports':
                data, mime = json_bytes(payload(args.report, args.components)), 'application/json'
            elif self.path == '/metrics':
                with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
                    stats = pool.submit(docker_stats) if args.docker else None
                    services = dict(zip(SERVICES,pool.map(scrape,SERVICES.values())))
                data = json_bytes(dict(at=time.time(),services=services,docker=stats.result() if stats else None))
                mime = 'application/json'
            else:
                return self.send_error(404)
            self.send_response(200)
            self.send_header('Content-Type', mime+'; charset=utf-8')
            self.send_header('Content-Length', str(len(data)))
            self.send_header('Cache-Control','no-store')
            self.send_header('X-Frame-Options','DENY')
            self.send_header('X-Content-Type-Options','nosniff')
            self.end_headers()
            self.wfile.write(data)
    with HTTPServer(('127.0.0.1', args.port), Handler) as server:
        print(f'http://127.0.0.1:{args.port}/', flush=True)
        server.serve_forever()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--report',action='append',default=[],type=Path,help='capacity-report.json, repeatable')
    parser.add_argument('--components', type=Path, help='component sandbox report.json')
    parser.add_argument('--export',type=Path,help='write offline HTML instead of serving')
    parser.add_argument('--port',type=int,default=9095)
    parser.add_argument('--docker',action='store_true',help='include local Compose middleware stats')
    args = parser.parse_args()
    if args.export:
        args.export.write_bytes(page(args.report,False,args.components))
    else:
        serve(args)
