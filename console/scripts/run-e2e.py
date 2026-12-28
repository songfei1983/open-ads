#!/usr/bin/env python3
"""Build a committed candidate and exercise the console against fresh real services."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import ipaddress
import hashlib
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import sys
import tarfile
import time
import urllib.error
import urllib.request

from importlib.util import module_from_spec, spec_from_file_location

REPO = Path(__file__).resolve().parents[2]
spec = spec_from_file_location('ui_runner', Path(__file__).with_name('run-ui-tests.py'))
ui = module_from_spec(spec)
spec.loader.exec_module(ui)


def request_json(url, data=None, token=None, expected=200, origin=None):
    headers = {'Content-Type': 'application/json'}
    if origin:
        headers['Origin'] = origin
    if token:
        headers['Authorization'] = 'Bearer ' + token
    req = urllib.request.Request(url, data=None if data is None else json.dumps(data).encode(), headers=headers)
    try:
        response = urllib.request.urlopen(req, timeout=10)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        assert response.code == expected, (response.code, expected)
        raw = response.read()
        return json.loads(raw) if raw else None


def check_books(sql, count):
    books = []
    for table in ('ssp_db.publisher_payable_ledger', 'dsp_db.advertiser_spend_ledger'):
        rows = sql(f'SELECT HEX(source_event_id),amount_micros,currency FROM {table} ORDER BY source_event_id')
        assert len(rows) == len({r[0] for r in rows}) == count, (table, len(rows), count)
        assert all(r[1:] == ['4200', 'USD'] for r in rows)
        books.append(rows)
    assert books[0] == books[1]
    return books[0]


def budget_metrics():
    # Aggregate stages only. Never copy request identifiers or labels from other families.
    try:
        with urllib.request.urlopen('http://127.0.0.1:28081/metrics', timeout=2) as response:
            return [line for line in response.read().decode().splitlines()
                    if line.startswith(('open_ads_dsp_valkey_', 'open_ads_dsp_budget_'))]
    except (OSError, ValueError) as exc:
        return {'error': type(exc).__name__}


def verify_budget(sql, fixture, evidence):
    # The smoke script books SDK and Supply once each, then the UI books one.
    initial = check_books(sql, 3)
    sdk = 'http://127.0.0.1:28080/sdk/v1/'
    origin = fixture['origin']
    body = {'placement_id': fixture['placement'], 'slot': {'id': 'leaderboard', 'width': 728, 'height': 90},
            'page': {'origin': origin, 'path': '/demo'}}

    def bid(_):
        return request_json(sdk + 'ad-requests', body, origin=origin)

    def balances(spent):
        rows = sql("""SELECT a.budget_scope,a.budget_limit_micros,a.spent_micros,a.leased_micros,
            (SELECT SUM(l.held_micros) FROM dsp_db.budget_lease l WHERE l.tenant_id=a.tenant_id
             AND l.line_item_id=a.line_item_id AND l.budget_scope=a.budget_scope AND l.period_start=a.period_start)
            FROM dsp_db.budget_account a ORDER BY a.budget_scope""")
        evidence.setdefault('accounts', []).append(rows)
        assert [r[0] for r in rows] == ['daily', 'lifetime'], rows
        assert rows[1][1] == '25200', rows
        for _, limit, booked, leased, held in rows:
            assert int(booked) == spent and int(leased) == int(held) == 25200 - spent, rows
            assert int(limit) >= spent + int(leased), rows

    balances(12600)
    evidence['before'] = budget_metrics()
    with ThreadPoolExecutor(max_workers=8) as pool:
        results = list(pool.map(bid, range(8)))
    evidence['statuses'] = [r['status'] for r in results]
    evidence['after'] = budget_metrics()
    balances(12600)
    winners = [r for r in results if r['status'] == 'filled']
    assert len(winners) == 3 and sum(r['status'] == 'no_fill' for r in results) == 5, [r['status'] for r in results]
    assert bid(None)['status'] == 'no_fill'
    balances(12600)
    for winner in winners:
        event = {'event_token': winner['ad']['event_token']}
        for status, code in (('accepted', 202), ('duplicate', 200)):
            assert request_json(sdk + 'impressions', event, expected=code)['status'] == status
    for _ in range(60):
        if sql("SELECT COUNT(*) FROM ssp_db.ssp_billable_outbox WHERE status='delivered'") == [['6']]:
            break
        time.sleep(.5)
    else:
        raise RuntimeError('budget notifications did not drain')
    assert bid(None)['status'] == 'no_fill'
    balances(25200)
    final = check_books(sql, 6)
    assert all(row in final for row in initial)
    auctions = {r['diagnostics']['auction_id'] for r in winners}
    delivered = sql("SELECT auction_id,HEX(event_id) FROM ssp_db.ssp_billable_outbox WHERE status='delivered'")
    assert len(auctions) == 3
    assert {event for auction, event in delivered if auction in auctions} == {
        row[0] for row in final if row not in initial}
    return dict(requests=8, filled=3, lifetime_micros=25200, spent_micros=25200, held_micros=0)


def verify_conflict(sql, token):
    # Reuse an actual delivered notice. Never write its reservation token to evidence.
    books = check_books(sql, 6)
    fields, = sql("""SELECT LOWER(HEX(event_id)),LOWER(HEX(source_event_key)),auction_id,bid_id,imp_id,
        reservation_ref,currency,DATE_FORMAT(occurred_at,'%Y-%m-%dT%H:%i:%s.%fZ')
        FROM ssp_db.ssp_billable_outbox WHERE status='delivered' ORDER BY occurred_at DESC LIMIT 1""")
    notice = dict(zip(('event_id', 'source_event_key', 'auction_id', 'bid_id', 'imp_id',
                       'reservation_ref', 'currency', 'occurred_at'), fields, strict=True))
    notice['amount_micros'] = 4200
    base = 'http://127.0.0.1:28081'
    callback = base + '/rtb/v1/billable/' + notice['bid_id']
    queue = base + '/admin/v1/quarantine'
    request_json(callback, notice, expected=204)
    conflict = notice | {'amount_micros': 4199}
    for _ in range(2):
        assert request_json(callback, conflict, expected=409)['code'] == 'reservation_conflict'
    pending, = request_json(queue, token=token)
    assert pending['status'] == 'pending' and pending['reason_code'] == 'settlement_conflict'
    assert pending['source_event_key'] == notice['source_event_key'] and pending['received_at']
    resolve = queue + '/' + pending['quarantine_id'] + '/resolve'
    reason = 'verified original spend against publisher payable'
    request_json(resolve, {'reason': reason}, expected=401)
    assert request_json(queue, token=token) == [pending]
    assert request_json(resolve, {'reason': reason}, token)['status'] == 'resolved'
    resolved, = request_json(queue, token=token)
    assert resolved == pending | {'status': 'resolved', 'resolved_at': resolved['resolved_at'],
                                  'resolution_reason': reason, 'resolution_principal': 'service:dsp-admin'}
    assert resolved['resolved_at']
    request_json(resolve, {'reason': 'replay'}, token)
    request_json(callback, notice, expected=204)
    assert request_json(queue, token=token) == [resolved]
    assert check_books(sql, 6) == books
    return {k: resolved[k] for k in ('reason_code', 'status', 'received_at', 'resolved_at', 'resolution_reason', 'resolution_principal')}


def verify_reversals(tokens, booking):
    """Use only the synthetic booking from this run and keep finance tokens outside the browser."""
    for service, port, ledger, suffix in (
        ('ssp', 28080, 'publisher-payable', ':reversal'),
        ('dsp', 28081, 'spend-ledger', '/reversal'),
    ):
        original = booking[service]
        if not re.fullmatch('[a-f0-9]{32}', original):
            raise ValueError('unexpected booking identifier')
        base = f'http://127.0.0.1:{port}/admin/v1/{ledger}'
        headers = {'Authorization': 'Bearer ' + tokens[service.upper() + '_FINANCE_TOKEN'],
                   'Content-Type': 'application/json', 'X-Actor': 'sandbox-finance'}

        def call(path, expected, data=None):
            body = None if data is None else json.dumps(data).encode()
            req = urllib.request.Request(base + path, data=body, headers=headers)
            try:
                response = urllib.request.urlopen(req, timeout=10)
            except urllib.error.HTTPError as error:
                response = error
            with response:
                if response.code != expected:
                    raise RuntimeError(f'{service} ledger expected {expected}, received {response.code}')
                return json.load(response)

        path = '/' + original + suffix
        adjustment = {'amount_micros': 2000, 'reason': 'sandbox-adjustment'}
        first = call(path, 201, adjustment)
        assert first['reverses_entry_id'] == original
        assert call(path, 201, adjustment) == first
        assert call(path, 422, {'amount_micros': 2201, 'reason': 'over-limit'})['code'] == 'reversal_rejected'
        for route in ('?limit=200', '/audit?limit=200'):
            rows = [r for r in call(route, 200) if r.get('reverses_entry_id') == original]
            assert len(rows) == 1 and rows[0]['entry_id'] == first['entry_id']
            assert rows[0]['amount_micros'] == -2000
            if route.startswith('/audit'):
                assert rows[0]['action'] == 'reversal' and rows[0]['reason'] == adjustment['reason']
                if service == 'dsp':
                    assert rows[0]['actor'] == 'service:dsp-finance'


def verify_tenant_boundary(namespace, first_token, second_token):
    """Two real DMP instances share storage but have distinct configured tenants."""
    def namespaces(port, token, payload=None):
        body = json.dumps(payload).encode() if payload else None
        req = urllib.request.Request(f'http://127.0.0.1:{port}/admin/v1/namespaces', data=body,
                                     headers={'Authorization': 'Bearer '+token, 'Content-Type': 'application/json'})
        with urllib.request.urlopen(req, timeout=10) as response:
            assert response.status == (201 if payload else 200)
            return json.load(response)

    assert not any(row['id'] == namespace for row in namespaces(28084, second_token))
    namespaces(28084, second_token, {'id': namespace, 'display_name': 'Second tenant',
                                    'hashing_algorithm': 'hmac-sha256', 'subject_key_version': 1,
                                    'retention_months': 3})
    for port, token, display in [(28082, first_token, 'Browser fixture'), (28084, second_token, 'Second tenant')]:
        rows = [row for row in namespaces(port, token) if row['id'] == namespace]
        assert len(rows) == 1 and rows[0]['display_name'] == display


def run_browser_with_outage(run, command, evidence, app, runtime_images):
    """Pause only this sandbox's DSP between the bid and the real impression POST."""
    with ThreadPoolExecutor(max_workers=1) as pool:
        browser = pool.submit(run, command)

        def await_signal(name, timeout):
            deadline = time.monotonic() + timeout
            while not (evidence/name).exists():
                if browser.done():
                    browser.result()
                    raise RuntimeError('Browser ended before ' + name)
                if time.monotonic() > deadline:
                    raise TimeoutError('Missing browser signal: ' + name)
                time.sleep(.05)

        await_signal('impression-ready', 150)
        if runtime_images:
            stop, resume = ['docker', 'pause', app+'-dsp'], ['docker', 'unpause', app+'-dsp']
        else:
            signal = ['docker', 'exec', app, 'sh', '-ec']
            stop = signal + ['kill -STOP "$(pidof dsp)"']
            resume = signal + ['kill -CONT "$(pidof dsp)"']
        run(stop)
        try:
            (evidence/'dsp-paused').touch()
            await_signal('retry-recorded', 15)
        finally:
            run(resume)
        browser.result()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--label', required=True)
    parser.add_argument('--revision', default='HEAD')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--runtime-image-prefix', help='test local PREFIX-service:<revision first 12 chars> runtime images')
    parser.add_argument('--subnet', type=ipaddress.IPv4Network, help='dedicated private Docker subnet when automatic allocation is exhausted')
    parser.add_argument('--check-scenarios', action='store_true', help='require 85% and all mandatory scenarios')
    args = parser.parse_args()
    if not __debug__:
        parser.error('E2E assertions require Python without -O')
    root = args.output.resolve()
    if not re.fullmatch('[a-z0-9-]{1,25}', args.label) or root.is_relative_to(REPO):
        parser.error('use a new short sandbox label and private output outside the repository')
    if args.runtime_image_prefix and not re.fullmatch('[a-z0-9][a-z0-9_.-]{0,50}', args.runtime_image_prefix):
        parser.error('runtime image prefix must be a local image name prefix')
    os.umask(0o077)
    root.mkdir(mode=0o700, parents=True, exist_ok=False)
    base = 'openads-i10-' + args.label
    env = {k: os.environ[k] for k in ('PATH', 'HOME', 'TMPDIR', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'DOCKER_HOST', 'DOCKER_CONTEXT', 'DOCKER_CONFIG') if k in os.environ}
    env.update(GOTOOLCHAIN='go1.27.5', GOWORK='off', GOENV='off', GOFLAGS='', PYTHONDONTWRITEBYTECODE='1')
    report = {'passed': False, 'api_substitutes': False, 'fixture_setup_via_api': True}
    owned = []
    network_owned = False
    compose = ['docker', 'compose', '-p', base, '-f', str(REPO/'deployments/docker-compose.yml')]
    if args.subnet:
        if args.subnet.prefixlen != 24 or not any(args.subnet.subnet_of(ipaddress.ip_network(block)) for block in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16')):
            parser.error('use an unused RFC1918 /24 subnet')
        override = root/'network.json'
        override.write_text(json.dumps({'networks': {'default': {'ipam': {'config': [{'subnet': str(args.subnet)}]}}}}))
        compose.extend(['-f', str(override)])
    with (root/'execution.log').open('wb') as log:
        def run(command, **kwargs):
            return subprocess.run([str(x) for x in command], cwd=REPO, env=env, stdout=log, stderr=log, check=True, timeout=600, **kwargs)

        def capture(command):
            return subprocess.check_output(command, cwd=REPO, env=env, stderr=log, timeout=60)

        def wait(command):
            for _ in range(120):
                if subprocess.run(command, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10).returncode == 0:
                    return
                time.sleep(.5)
            raise RuntimeError('real service readiness deadline exceeded')

        try:
            # Compose mounts these checkout files; require them to match the built candidate.
            run(['git', '-c', 'core.fsmonitor=false', 'diff', '--exit-code', args.revision, '--', 'ssp', 'dsp', 'dmp', 'identity', 'deployments/docker-compose.yml', 'deployments/mariadb-init', 'deployments/valkey'])
            for suffix in ('mariadb', 'valkey', 'clickhouse', 'app', 'browser', 'app-ssp', 'app-dsp', 'app-dmp', 'app-dmp-other', 'app-console'):
                if capture(['docker', 'ps', '-aq', '--filter', 'name=^/'+base+'-'+suffix+'$']).strip():
                    raise RuntimeError('sandbox container name already exists')
            for kind in ('ps', 'volume ls', 'network ls'):
                flags = ['-aq'] if kind == 'ps' else ['-q']
                if capture(['docker', *kind.split(), *flags, '--filter', 'label=com.docker.compose.project='+base]).strip():
                    raise RuntimeError('sandbox label already owns resources; choose a new label')
            for port in (28080, 28081, 28082, 28083, 28084):
                with socket.socket() as probe:
                    probe.bind(('127.0.0.1', port))
            architecture = capture(['docker', 'info', '--format', '{{.Architecture}}']).decode().strip()
            arch = {'aarch64': 'arm64', 'arm64': 'arm64', 'x86_64': 'amd64', 'amd64': 'amd64'}[architecture]
            run([sys.executable, REPO/'deployments/scripts/build-release.py', '--revision', args.revision, '--arch', arch, '--output', root/'build'])
            manifest = json.loads((root/'build/manifest.json').read_text())
            report['revision'] = manifest['revision']
            release = root/'release'
            release.mkdir()
            with tarfile.open(root/'build/release.tar.gz') as archive:
                archive.extractall(release, filter='data')
            runtime_images = {}
            if args.runtime_image_prefix:
                for service in ('ssp', 'dsp', 'dmp', 'console'):
                    tag = f'{args.runtime_image_prefix}-{service}:{manifest["revision"][:12]}'
                    info = json.loads(capture(['docker', 'image', 'inspect', tag]))[0]
                    assert info['Os'] == 'linux' and info['Architecture'] == arch
                    assert info['Config']['Labels']['org.opencontainers.image.revision'] == manifest['revision']
                    digest = capture(['docker', 'run', '--rm', '--network', 'none', '--entrypoint', 'sha256sum', info['Id'], '/'+service]).decode().split()[0]
                    assert digest == manifest['files']['bin/'+service], 'runtime binary differs from the fixed release'
                    runtime_images[service] = info['Id']
                web = [(p.replace('console-web/', '/app/web/', 1), digest) for p, digest in manifest['files'].items() if p.startswith('console-web/')]
                hashes = capture(['docker', 'run', '--rm', '--network', 'none', '--entrypoint', 'sha256sum', runtime_images['console'], *[p for p, _ in web]]).decode().splitlines()
                assert [line.split()[0] for line in hashes] == [digest for _, digest in web], 'runtime web files differ from the fixed release'
                report['runtime_images'] = runtime_images
            config = json.loads(capture(compose+['config', '--format', 'json']))['services']
            # Fresh synthetic credentials; no developer/production tokens are inherited.
            import secrets
            tokens = {s.upper()+'_ADMIN_TOKEN': secrets.token_hex(24) for s in ('ssp', 'dsp', 'dmp')}
            tokens.update({s.upper()+'_FINANCE_TOKEN': secrets.token_hex(24) for s in ('ssp', 'dsp')})
            for service in ('mariadb', 'valkey', 'clickhouse'):
                name = base+'-'+service
                owned.append(name)
                network_owned = True
                run(compose+['run', '-d', '--no-deps', '--name', name, service])
            wait(['docker', 'exec', base+'-mariadb', 'sh', '-c', 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NBe "SELECT COUNT(*) FROM dsp_db.tenant"'])
            # The entrypoint runs migrations on a temporary loopback-only server.
            # Probe the same host as DMP before its one-time store initialization.
            wait(['docker', 'exec', base+'-clickhouse', 'sh', '-c',
                  'clickhouse-client --host "$1" --user "$CLICKHOUSE_USER" --query "SELECT count() FROM dmp.dmp_idempotency"',
                  'probe', base+'-clickhouse'])
            app = base+'-app'
            (root/'assets').mkdir()
            owned.append(app)
            ports = [arg for port in range(8080, 8085) for arg in ('-p', f'127.0.0.1:{port+20000}:{port}')]
            run(['docker', 'run', '--rm', '-d', '--name', app, '--user', f'{os.getuid()}:{os.getgid()}', '--network', base+'_default', '-v', str(root)+':/probe', *ports,
                 '--entrypoint', '/bin/sh', 'valkey/valkey:7.2-alpine', '-c', 'sleep 7200'])
            other_token = secrets.token_hex(24)
            for instance in ('dmp', 'dmp-other', 'dsp', 'ssp', 'console'):
                service = instance.split('-')[0]
                settings = config[service]['environment'] | tokens | {
                    'SSP_DB_HOST': base+'-mariadb', 'DSP_DB_HOST': base+'-mariadb',
                    'CLICKHOUSE_ADDR': base+'-clickhouse:9000', 'VALKEY_ADDR': base+'-valkey:6379', 'DSP_VALKEY_ADDR': base+'-valkey:6379',
                    'DSP_URL': 'http://127.0.0.1:8081', 'DMP_URL': 'http://127.0.0.1:8082',
                    'DSP_BASE_NOTICE_URL': 'http://127.0.0.1:8081', 'SSP_INTERNAL_URL': 'http://127.0.0.1:8080',
                    'OPENADS_ASSET_STORE_ROOT': '/probe/assets', 'DSP_SETTLEMENT_CACHE_EPOCH': base,
                    'SSP_ADMIN_URL': 'http://127.0.0.1:8080', 'DSP_ADMIN_URL': 'http://127.0.0.1:8081', 'DMP_ADMIN_URL': 'http://127.0.0.1:8082',
                    'CONSOLE_WEB_DIR': '/probe/release/console-web', 'CONSOLE_PORT': '8083'}
                if instance == 'dmp-other':
                    settings.update(DMP_PORT='8084', DMP_ADMIN_TENANT_ID=secrets.token_hex(16),
                                    DMP_ADMIN_TOKEN=other_token, DMP_INTERNAL_TOKEN=secrets.token_hex(24))
                flags = [arg for key, value in settings.items() for arg in ('-e', f'{key}={value}')]
                if runtime_images:
                    if service == 'console':
                        flags += ['-e', 'CONSOLE_WEB_DIR=/app/web']
                    name = app+'-'+instance
                    owned.append(name)
                    run(['docker', 'run', '--rm', '-d', '--name', name, '--user', f'{os.getuid()}:{os.getgid()}',
                         '--network', 'container:'+app, '-v', str(root)+':/probe', *flags, runtime_images[service]])
                else:
                    run(['docker', 'exec', '-d', *flags, app, '/bin/sh', '-c', f'/probe/release/bin/{service} >/probe/{instance}.log 2>&1'])
            for port in range(28080, 28085):
                wait(['curl', '-fsS', f'http://127.0.0.1:{port}/healthz'])
            wait(['curl', '-fsS', 'http://127.0.0.1:28082/readyz'])
            fixture = root/'fixture.json'
            seed_env = env | tokens | {'SSP_BASE_URL': 'http://127.0.0.1:28080', 'DSP_BASE_URL': 'http://127.0.0.1:28081',
                'SSP_DSP_BID_URL': 'http://127.0.0.1:8081/openrtb2/bid', 'SSP_DSP_CALLBACK_HOST': '127.0.0.1',
                'FILLED_PATH_FIXTURE_FILE': str(fixture), 'FILLED_PATH_SITE_DOMAIN': base+'.test',
                'FILLED_PATH_DAILY_BUDGET_MICROS': '10000000000', 'FILLED_PATH_LIFETIME_BUDGET_MICROS': '25200',
                'FILLED_PATH_SINGLE_BID': '1'}
            subprocess.run(['bash', str(REPO/'ssp/scripts/filled-path.sh')], cwd=REPO, env=seed_env, stdout=log, stderr=log, check=True, timeout=180)
            namespace = 'i10-browser-namespace'
            request = urllib.request.Request('http://127.0.0.1:28082/admin/v1/namespaces', data=json.dumps({'id': namespace, 'display_name': 'Browser fixture', 'hashing_algorithm': 'hmac-sha256', 'subject_key_version': 1, 'retention_months': 3}).encode(), headers={'Authorization': 'Bearer '+tokens['DMP_ADMIN_TOKEN'], 'Content-Type': 'application/json'})
            with urllib.request.urlopen(request, timeout=10) as response:
                assert response.status == 201
            wait(['curl', '-fsS', 'http://127.0.0.1:28084/readyz'])
            verify_tenant_boundary(namespace, tokens['DMP_ADMIN_TOKEN'], other_token)
            fixture.write_text(json.dumps(json.loads(fixture.read_text()) | {'namespace': namespace, 'label': args.label})+'\n')
            run(['npm', '--prefix', 'console', 'ci', '--ignore-scripts', '--no-audit', '--no-fund'])
            # A digest-pinned local browser image is also usable offline.
            if '@sha256:' not in ui.IMAGE or subprocess.run(
                ['docker', 'image', 'inspect', ui.IMAGE], env=env, stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL, timeout=30,
            ).returncode:
                run(['docker', 'pull', ui.IMAGE])
            browser = base+'-browser'
            owned.append(browser)
            (root/'browser').mkdir()
            (root/'browser/scenario-15.ok').write_text('passed\n')
            run_browser_with_outage(run, ['docker', 'run', '--rm', '--init', '--name', browser, '--network', 'container:'+app, '--cap-drop', 'ALL', '--security-opt', 'no-new-privileges', '--shm-size', '512m', '--user', f'{os.getuid()}:{os.getgid()}',
                 '-v', str(REPO/'console')+':/work:ro', '-v', str(root)+':/evidence', '-w', '/work', '-e', 'CONSOLE_REAL_FIXTURE=/evidence/fixture.json', '-e', 'CONSOLE_E2E_OUTPUT=/evidence/browser', ui.IMAGE, 'npx', 'playwright', 'test'], root/'browser', app, runtime_images)
            stats = json.loads((root/'browser/ui-report.json').read_text())['stats']
            assert stats['expected'] == 3 and stats['unexpected'] == stats['flaky'] == stats['skipped'] == 0
            workflow = json.loads((root/'browser/ledger-check.json').read_text())
            assert workflow == {'ssp_added': 1, 'dsp_added': 1, 'amount_micros': 4200, 'currency': 'USD', 'outbox_delivered': True}
            # Browser code comes from the immutable release, not the mutable checkout.
            for relative, expected in manifest['files'].items():
                if relative.startswith('console-web/'):
                    assert hashlib.sha256((release/relative).read_bytes()).hexdigest() == expected
            pictures = sorted((root/'browser').glob('*.png'))
            assert len(pictures) >= 6
            def sql(query):
                result = capture(['docker', 'exec', base+'-mariadb', 'sh', '-c',
                                  'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NB -e "$1"', 'sql', query])
                return [line.split('\t') for line in result.decode().splitlines()]

            report['budget_probe'] = {}
            report['budget'] = verify_budget(sql, json.loads(fixture.read_text()), report['budget_probe'])
            (root/'browser/scenario-11.ok').write_text('passed\n')
            report['quarantine'] = verify_conflict(sql, tokens['DSP_ADMIN_TOKEN'])
            (root/'browser/scenario-16.ok').write_text('passed\n')
            verify_reversals(tokens, json.loads((root/'browser/booking.json').read_text()))
            (root/'browser/scenario-13.ok').write_text('passed\n')
            scenarios = set(range(1, 17))
            mandatory = scenarios - {1, 4, 5}
            verified = {i for i in scenarios if (root/'browser'/f'scenario-{i}.ok').is_file()}
            report['scenarios'] = {'passed_ids': sorted(verified), 'total': len(scenarios),
                                   'coverage_percent': 100 * len(verified) / len(scenarios),
                                   'mandatory_missing': sorted(mandatory - verified)}
            if args.check_scenarios and (mandatory - verified or 100 * len(verified) < 85 * len(scenarios)):
                raise RuntimeError('Scenario coverage below target or mandatory evidence missing')
            report.update(passed=True, browser_tests=stats['expected'], ledger=workflow, screenshot_sha256={p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in pictures}, image=ui.IMAGE)
        finally:
            # Keep private fixtures and screenshots out of CI logs. Report only
            # static test names and source locations when a browser test fails.
            browser_report = root/'browser/ui-report.json'
            if browser_report.exists():
                try:
                    def summarize(suites):
                        for suite in suites:
                            for spec in suite.get('specs', []):
                                if not spec.get('ok', False):
                                    print(f"Browser test failed: {spec.get('title')} "
                                          f"({spec.get('file')}:{spec.get('line')})", file=sys.stderr)
                                    for test in spec.get('tests', []):
                                        for result in test.get('results', []):
                                            for error in result.get('errors', []):
                                                locations = re.findall(
                                                    r'workflows\.e2e\.spec\.mjs:\d+:\d+',
                                                    error.get('stack', ''))
                                                if locations:
                                                    print('Assertion location:', locations[0], file=sys.stderr)
                            summarize(suite.get('suites', []))
                    summarize(json.loads(browser_report.read_text()).get('suites', []))
                except (OSError, ValueError, TypeError):
                    print('Browser report could not be summarized', file=sys.stderr)
            for name in reversed(owned):
                with (root/(name+'.container.log')).open('wb') as diagnostic:
                    subprocess.run(['docker', 'logs', name], env=env, stdout=diagnostic, stderr=subprocess.STDOUT, timeout=30)
                subprocess.run(['docker', 'rm', '-f', name], env=env, stdout=log, stderr=log, timeout=30)
            if network_owned:
                subprocess.run(['docker', 'network', 'rm', base+'_default'], env=env, stdout=log, stderr=log, timeout=30)
            (root/'summary.json').write_text(json.dumps(report, indent=2)+'\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
