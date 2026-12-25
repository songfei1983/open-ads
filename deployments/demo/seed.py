"""Install demo fixtures into an empty local Docker Compose development stack."""
import hashlib
import hmac
import json
from pathlib import Path
import subprocess
import time
import urllib.error
import urllib.request
import uuid

HERE = Path(__file__).resolve().parent
DC = ['docker', 'compose', '-f', str(HERE.parent / 'docker-compose.yml')]
services = json.loads(subprocess.check_output(DC + ['config', '--format', 'json']))['services']
ports = {'ssp': 8080, 'dsp': 8081, 'dmp': 8082}
origin = 'http://127.0.0.1:8083'


def api(service, path, data, internal=False, sdk=False):
    role = 'INTERNAL' if internal else 'ADMIN'
    prefix = '/sdk/v1/' if sdk else '/' + role.lower() + '/v1/'
    headers = {'Content-Type': 'application/json'}
    if sdk:
        headers['Origin'] = origin
    else:
        key = services[service]['environment'][service.upper() + '_' + role + '_TOKEN']
        headers['Authorization'] = 'Bearer ' + key
    url = f'http://127.0.0.1:{ports[service]}' + prefix + path
    request = urllib.request.Request(url, json.dumps(data).encode(), headers)
    try:
        with urllib.request.urlopen(request, timeout=10) as response:
            return json.loads(response.read() or b'{}')
    except urllib.error.HTTPError as error:
        if path != 'ad-requests' or error.code not in (404, 503):
            print(service, path, error.code, error.read()[:200])
        raise


def approve_pending_creatives(endpoint):
    """Approve fixtures for the local demo stack (never used for production DSPs)."""
    listing = api('ssp', f'dsp-endpoints/{endpoint}/creative-whitelist', {})
    for entry in listing.get('whitelist', []):
        if entry.get('review_state') == 'pending':
            api('ssp', f'dsp-endpoints/{endpoint}/creative-reviews/{entry["creative_id"]}',
                {'decision': 'approve', 'reviewer': 'demo-seed',
                 'note': 'local demo fixture approval'})


def upload(width):
    asset = HERE / f'demo-{width}.png'
    digest = hashlib.sha256(asset.read_bytes()).hexdigest()
    token = services['dsp']['environment']['DSP_ADMIN_TOKEN']
    result = subprocess.check_output([
        'curl', '-fsS', '--max-time', '15', '-H', '@-',
        '-F', 'file=@' + asset.name + ';type=image/png', '-F', 'expected_sha256=' + digest,
        'http://127.0.0.1:8081/admin/v1/creative-assets'
    ], cwd=HERE, input=f'Authorization: Bearer {token}\n'.encode())
    return json.loads(result)['asset_ref']


def sql(query):
    cmd = DC + ['exec', '-T', 'mariadb', 'sh', '-c',
                'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NB --default-character-set=utf8mb4']
    return subprocess.check_output(cmd, input=query.encode()).decode().strip()


def publish(seed):
    for service, table, pk, path in [
        ('dsp', 'campaign', 'campaign_id', 'campaigns'),
        ('dsp', 'creative', 'creative_id', 'creatives'),
        ('dsp', 'line_item', 'line_item_id', 'line-items'),
        ('ssp', 'publisher', 'publisher_id', 'publishers'),
        ('ssp', 'property', 'property_id', 'properties'),
        ('ssp', 'auction_policy', 'auction_policy_id', 'auction-policies'),
        ('ssp', 'placement', 'placement_id', 'placements'),
        ('ssp', 'supply_endpoint', 'endpoint_id', 'supply-endpoints'),
        ('ssp', 'dsp_endpoint', 'dsp_endpoint_id', 'dsp-endpoints'),
    ]:
        condition = " WHERE name NOT LIKE 'demo 05%'" if table == 'placement' else ''
        ids = sql(f'SELECT lower(hex({pk})) FROM {service}_db.{table}' + condition)
        for key in ids.splitlines():
            if '0x' + key.upper() not in seed:
                raise RuntimeError('Unexpected resource in development database')
            api(service, f'{path}/{key}/publish', {'version': 1})
    videos = sql("SELECT creative_id FROM dsp_db.dsp_vast_creative WHERE line_item_id IS NOT NULL")
    for video in videos.splitlines():
        api('dsp', 'vast-creatives/' + video + '/publish', {'version': 1})
    endpoint = sql("SELECT lower(hex(dsp_endpoint_id)) FROM ssp_db.dsp_endpoint WHERE name='demo DSP'")
    result = api('dsp', 'ssp/creative-registry/sync', {'dsp_endpoint_id': endpoint})
    if result['accepted_count'] != 3:
        raise RuntimeError('Expected two banner creatives and one video creative')
    approve_pending_creatives(endpoint)


def audience():
    ns, provider, segment = 'demo-publisher', 'demo-provider', 'demo-readers'
    api('dmp', 'namespaces', dict(id=ns, display_name='demo Publisher',
        hashing_algorithm='hmac-sha256', subject_key_version=1, retention_months=3))
    api('dmp', 'providers', dict(id=provider, display_name='demo Media',
        namespace=ns, license_version='demo-v1'))
    api('dmp', 'segments', dict(id=segment, provider_id=provider, name='demo Readers',
        description='两名虚拟读者，其中一名已撤回授权。'))
    tokens = sorted(hashlib.sha256(f'demo-{n}'.encode()).hexdigest() for n in (1, 2))
    content = ''.join(f'{token}\t1\t{segment}\n' for token in tokens)
    snap = api('dmp', 'snapshots', dict(provider_id=provider, namespace=ns,
        schema_version=1, source_version='demo-v1', expected_rows=2,
        expected_checksum=hashlib.sha256(content.encode()).hexdigest()), internal=True)
    path = 'snapshots/' + snap['snapshot_id']
    api('dmp', path + '/rows', {'rows': [dict(subject_token=t, subject_key_version=1,
        segment_ids=[segment]) for t in tokens]}, internal=True)
    for action in ('verify', 'publish'):
        api('dmp', path + '/' + action, {}, internal=True)
    api('dmp', 'identity:revoke', dict(revocation_id=str(uuid.uuid4()), namespace=ns,
        subject_tokens=[dict(token=tokens[0], key_version=1)]), internal=True)


def trace_audience():
    """Publish a synthetic subject matching the test-delivery consent value."""
    env = services['ssp']['environment']
    ns, provider, segment = env['SSP_DMP_NAMESPACE'], env['SSP_DMP_PROVIDER_ID'], 'demo-trace-readers'
    subject = 'sandbox-consent-demo-01'
    token = hmac.new(bytes.fromhex(env['SSP_SUBJECT_HMAC_KEY']),
                     (ns + '\0' + subject).encode(), hashlib.sha256).hexdigest()
    api('dmp', 'namespaces', dict(id=ns, display_name='demo Trace Publisher',
        hashing_algorithm='hmac-sha256', subject_key_version=1, retention_months=3))
    api('dmp', 'providers', dict(id=provider, display_name='demo Trace Media',
        namespace=ns, license_version='demo-trace-v1'))
    api('dmp', 'segments', dict(id=segment, provider_id=provider, name='demo Trace Readers'))
    checksum = hashlib.sha256(f'{token}\t1\t{segment}\n'.encode()).hexdigest()
    snap = api('dmp', 'snapshots', dict(provider_id=provider, namespace=ns,
        schema_version=1, source_version='demo-trace-v1', expected_rows=1,
        expected_checksum=checksum), internal=True)
    path = 'snapshots/' + snap['snapshot_id']
    api('dmp', path + '/rows', {'rows': [dict(subject_token=token, subject_key_version=1,
        segment_ids=[segment])]}, internal=True)
    for action in ('verify', 'publish'):
        api('dmp', path + '/' + action, {}, internal=True)


def verify():
    cases = sql("SELECT name,lower(hex(placement_id)),width_px,height_px FROM ssp_db.placement "
                "WHERE published_version > 0 AND media_type='banner' AND name NOT LIKE 'demo 07%' ORDER BY name").splitlines()
    if len(cases) != 4:
        raise RuntimeError('Expected four published placements')
    video = sql("SELECT count(*) FROM ssp_db.placement WHERE media_type='video' "
                "AND name LIKE 'demo 06%' AND status='active' AND published_version=version AND published_version>0")
    if video != '1':
        raise RuntimeError('Expected one published demo video placement')
    creative = '01a26f9b7bde00000000000000000006'
    token = services['dsp']['environment']['DSP_ADMIN_TOKEN']
    request = urllib.request.Request(
        'http://127.0.0.1:8081/admin/v1/vast-creatives/' + creative + '/vast',
        headers={'Authorization': 'Bearer ' + token})
    with urllib.request.urlopen(request, timeout=10) as response:
        import xml.etree.ElementTree as ET
        doc = ET.fromstring(response.read())
        if doc.attrib.get('version') != '4.2' or doc.find('.//MediaFile') is None:
            raise RuntimeError('Invalid demo VAST document')
    with urllib.request.urlopen(origin + '/ui/assets/demo-instream.mp4', timeout=10) as response:
        if response.status != 200:
            raise RuntimeError('Demo video is unavailable')
    print('demo 06 视频位已发布，VAST 与 MP4 可用。', flush=True)
    audience_key = sql("SELECT lower(hex(placement_id)) FROM ssp_db.placement WHERE name LIKE 'demo 07%'")
    if not audience_key:
        raise RuntimeError('Expected a published demo audience placement')
    for attempt in range(45):
        try:
            result = api('ssp', 'ad-requests', dict(placement_id=audience_key,
                slot=dict(id='demo-audience', width=728, height=90),
                page=dict(origin='https://publisher.test', path='/demo'),
                consent=dict(source='test-fixture', value='sandbox-consent-demo-01')), sdk=True)
            if result.get('status') == 'filled':
                break
        except urllib.error.HTTPError as error:
            if error.code not in (404, 503) or attempt == 44:
                raise
        time.sleep(1)
    else:
        raise RuntimeError('Demo audience placement did not fill')
    print('demo 07 受众解析广告位已发布并完成请求。', flush=True)
    video_key = sql("SELECT lower(hex(placement_id)) FROM ssp_db.placement WHERE name LIKE 'demo 06%'")
    for attempt in range(45):
        result = api('ssp', 'ad-requests', dict(placement_id=video_key,
            slot=dict(id='demo-video', width=640, height=360),
            page=dict(origin='https://publisher.test', path='/demo')), sdk=True)
        if result.get('status') == 'filled':
            if result['ad'].get('format') != 'vast' or not result['ad'].get('event_token'):
                raise RuntimeError('Invalid video bid')
            break
        time.sleep(1)
    else:
        raise RuntimeError('Demo video did not fill')
    event = dict(event_id=uuid.uuid4().hex, event_token=result['ad']['event_token'],
                 occurred_at=time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()))
    for expected in ('accepted', 'duplicate'):
        if api('ssp', 'impressions', event, sdk=True)['status'] != expected:
            raise RuntimeError('Video impression: ' + expected)

    for i, row in enumerate(cases):
        name, key, width, height = row.split('\t')
        request = dict(placement_id=key, slot=dict(id='demo', width=int(width), height=int(height)),
                       page=dict(origin='https://publisher.test', path='/demo'))
        for _ in range(45):
            # Publication is asynchronous. An older manifest can still return 404.
            try:
                result = api('ssp', 'ad-requests', request, sdk=True)
            except urllib.error.HTTPError as error:
                if error.code not in (404, 503) or _ == 44:
                    raise
                time.sleep(1)
                continue
            if i >= 2 or result['status'] == 'filled':
                break
            time.sleep(1)
        print(name, result['status'], flush=True)
        if result['status'] != ('filled' if i < 2 else 'no_fill'):
            raise RuntimeError(name)
        if i < 2:
            event = dict(event_id=uuid.uuid4().hex, event_token=result['ad']['event_token'],
                         occurred_at=time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()))
            for expected in ('accepted', 'duplicate'):
                if api('ssp', 'impressions', event, sdk=True)['status'] != expected:
                    raise RuntimeError(expected)
    for _ in range(30):
        counts = sql('''
            SELECT count(*) FROM ssp_db.publisher_payable_ledger;
            SELECT count(*) FROM dsp_db.advertiser_spend_ledger;
            SELECT count(*) FROM ssp_db.ssp_billable_outbox;
            SELECT count(*) FROM ssp_db.ssp_billable_outbox
              WHERE status='delivered' AND currency='USD' AND amount_micros=4200;
            SELECT count(*) FROM ssp_db.publisher_payable_ledger
              WHERE currency='USD' AND amount_micros=4200;
            SELECT count(*) FROM dsp_db.advertiser_spend_ledger
              WHERE currency='USD' AND amount_micros=4200;
        ''')
        if counts.splitlines() == ['3'] * 6:
            print('三笔应付与三笔消耗已入账，重复曝光未重复计费。')
            return
        time.sleep(1)
    raise RuntimeError('Check payable/spend ledgers: ' + counts)


def main():
    for port in ports.values():
        for attempt in range(120):
            try:
                with urllib.request.urlopen(f'http://127.0.0.1:{port}/healthz', timeout=2):
                    break
            except OSError:
                if attempt == 119:
                    raise
                time.sleep(1)
    tables = ['ssp_db.publisher', 'ssp_db.auction_policy', 'ssp_db.dsp_endpoint',
              'ssp_db.publisher_payable_ledger', 'dsp_db.advertiser', 'dsp_db.creative',
              'dsp_db.advertiser_spend_ledger', 'dsp_db.dsp_notice_quarantine']
    checks = ' OR '.join(f'EXISTS(SELECT 1 FROM {table})' for table in tables)
    if sql('SELECT ' + checks) != '0':
        raise SystemExit('已有业务或演示数据，停止导入。请使用空白开发实例。')
    rows = subprocess.check_output(DC + ['exec', '-T', 'clickhouse', 'sh', '-c',
        'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" '
        '--query "SELECT count() FROM dmp.dmp_namespace_version"'])
    if int(rows):
        raise SystemExit('DMP 已有命名空间，停止导入。')
    seed = (HERE / 'demo-seed.sql').read_text(encoding='utf-8')
    for width in (728, 300):
        if upload(width) not in seed:
            raise RuntimeError(f'Unexpected asset reference for {width}')
    sql(seed)
    publish(seed)
    audience()
    trace_audience()
    verify()
    print(origin + '/?mode=live')


if __name__ == '__main__':
    main()
