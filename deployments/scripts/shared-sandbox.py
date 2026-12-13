#!/usr/bin/env python3
"""Manual I8 shared sandbox: real replicas, mTLS, independent revocation restore."""
import argparse
import datetime
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import ssl
import subprocess
import tarfile
import time
import urllib.error
import urllib.request
import uuid

REPO = Path(__file__).resolve().parents[2]
TENANT='00000000-0000-0000-0000-000000000001'
NAMESPACE='publisher-account-v1'
PROVIDER='dmp-provider-01'
SEGMENT='seg-tech-enthusiasts'


def notice_url(service, concentrated=False):
    if service not in ('dspa','dspb'):raise ValueError('invalid DSP role')
    return 'https://'+('dspb' if concentrated else service)+':8081'


def run(args, **options):
    return subprocess.check_output(args, **options)


def verify_restore(seal, backup, journal, now=None):
    now=now or datetime.datetime.now(datetime.timezone.utc)
    created=datetime.datetime.fromisoformat(seal['backup_created_at'])
    if created>now or now-created>datetime.timedelta(days=90):
        raise RuntimeError('backup outside approved restore window')
    for key,path in [('backup_sha256',backup),('journal_sha256',journal)]:
        if hashlib.sha256(path.read_bytes()).hexdigest()!=seal[key]:
            raise RuntimeError('restore inventory checksum mismatch')


def argument_parser():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--label',required=True)
    parser.add_argument('--output',type=Path,required=True)
    parser.add_argument('--image-tag',required=True)
    parser.add_argument('--release',type=Path,required=True)
    parser.add_argument('--sustained', nargs='?', type=int, choices=(10, 30), const=10,
                        help='minutes after 120s warmup (default 10 when specified, otherwise 20s smoke)')
    parser.add_argument('--acceptance-profile',choices=('strict','local-dev'),default='strict')
    parser.add_argument('--rotate-certificates',action='store_true',help='exercise controlled CA/leaf rotation before independent recovery')
    parser.add_argument('--mariadb-redo-mib',type=int,choices=(96,1024),help='override InnoDB redo size in the disposable sandbox')
    parser.add_argument('--mariadb-buffer-mib',type=int,choices=(128,1024),help='override only the MariaDB buffer pool for comparison')
    parser.add_argument('--postgres',action='store_true',help='B: use isolated PostgreSQL for SSP and DSP')
    parser.add_argument('--pg-short-checkpoints',action='store_true',help='test 30-second PostgreSQL checkpoints')
    parser.add_argument('--pg-open-datasync',action='store_true',help='use synchronous WAL writes in B')
    parser.add_argument('--smooth-outbox',action='store_true',help='poll the SSP billable outbox every 20 ms when idle')
    parser.add_argument('--isolate-win-pool',action='store_true',help='opt in to DSP 12+4 connections')
    parser.add_argument('--concentrated-notices',action='store_true',help='diagnostic stress profile: route all notices to DSP B')
    return parser


def main():
    parser = argument_parser()
    args = parser.parse_args()
    if args.pg_short_checkpoints and (not args.postgres or args.pg_open_datasync):
        parser.error('--pg-short-checkpoints requires PostgreSQL with default WAL sync')
    if args.pg_open_datasync and not args.postgres:
        parser.error('--pg-open-datasync requires --postgres')
    db_service='postgres' if args.postgres else 'mariadb'
    if args.postgres:
        import postgres_sandbox as pg
        if args.mariadb_buffer_mib or args.mariadb_redo_mib:
            parser.error('MariaDB tuning cannot be combined with PostgreSQL')
    if not re.fullmatch('[a-z0-9-]{1,25}',args.label):parser.error('invalid label')
    if args.rotate_certificates:
        help_text=run(['openssl','ca','-help'],stderr=subprocess.STDOUT,text=True)
        if '-startdate' not in help_text or '-enddate' not in help_text:raise RuntimeError('OpenSSL explicit certificate validity options required')
    spec=importlib.util.spec_from_file_location('release_guard',REPO/'deployments/scripts/check-release.py')
    guard=importlib.util.module_from_spec(spec);spec.loader.exec_module(guard)
    manifest=guard.verify_release(args.release,'shared')
    for service in ('ssp','dsp','dmp','console'):
        image=json.loads(run(['docker','image','inspect',f'openads-i8-{service}:{args.image_tag}']))[0]
        if image['Config']['Labels']['org.opencontainers.image.revision']!=manifest['revision']:
            raise RuntimeError('image revision differs from immutable release')
    os.umask(0o077)
    args.output.mkdir(mode=0o700,parents=True,exist_ok=False)
    root=args.output.resolve()
    base='openads-i8-shared-'+args.label
    config=json.loads(run(['docker','compose','-f',str(REPO/'deployments/docker-compose.yml'),'config','--format','json']))
    services=config['services']
    credentials={key:secrets.token_hex(24) for key in ('root','ssp_db','dsp_db','ssp_cache','dsp_cache','dmp_cache','cache_diagnostic','ch','ssp_admin','dsp_admin','dmp_admin','internal','ssp_internal')}
    credentials|={k:secrets.token_hex(32) for k in ('lease_key','token_key','hmac_key')}
    def openssl(*arguments):
        with (root/'certificate-generation.log').open('ab') as log:
            subprocess.run(['openssl',*arguments],stdout=subprocess.DEVNULL,stderr=log,check=True)
    ca=root/'ca';ca.mkdir()
    ca_config=ca/'openssl.cnf'
    ca_config.write_text('[req]\ndistinguished_name=dn\nx509_extensions=v3_ca\n[dn]\n[v3_ca]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n')
    openssl('req','-config',str(ca_config),'-extensions','v3_ca','-x509','-newkey','ec','-pkeyopt','ec_paramgen_curve:P-256','-nodes','-days','1','-subj','/CN=I8 Sandbox CA','-keyout',str(ca/'key.pem'),'-out',str(ca/'ca.pem'))
    for name in ('ssp','dspa','dspb','dmp','operator','other','rogue'):
        directory=root/'certs'/name;directory.mkdir(parents=True)
        openssl('req','-new','-newkey','ec','-pkeyopt','ec_paramgen_curve:P-256','-nodes','-subj','/CN='+name,'-keyout',str(directory/'key.pem'),'-out',str(directory/'request.csr'))
        ext=directory/'extensions'
        ext.write_text('subjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid,issuer\nbasicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth,clientAuth\nsubjectAltName=DNS:'+name+',DNS:localhost,IP:127.0.0.1,URI:spiffe://sandbox/'+name+'\n')
        openssl('x509','-req','-in',str(directory/'request.csr'),'-CA',str(ca/'ca.pem'),'-CAkey',str(ca/'key.pem'),'-CAcreateserial','-days','1','-extfile',str(ext),'-out',str(directory/'cert.pem'))
        shutil.copy(ca/'ca.pem',directory/'ca.pem')
    init=root/'mariadb-init';shutil.copytree(REPO/'deployments/mariadb-init',init)
    for file in init.glob('*.sql'):
        file.write_text(file.read_text().replace('ssp_pass',credentials['ssp_db']).replace('dsp_pass',credentials['dsp_db']))
    acl=root/'users.acl'
    commands=' +ping +get +set +del +mget +eval +hget +hset +hincrby +pexpire +pexpireat +exists +zadd +zrem +zcard +zremrangebyscore +zrangebyscore +time'
    acl.write_text('user default off\n'+''.join(f'user {s} on >{credentials[s+"_cache"]} ~{s}:*'+commands+(' +info' if s=='dsp' else '')+'\n' for s in ('ssp','dsp','dmp')))
    with acl.open('a') as output:output.write(f'user diagnostic on >{credentials["cache_diagnostic"]} -@all +info +latency\n')
    # The host parent stays 0700; only this read-only mount is visible to Valkey UID 999.
    acl.chmod(0o444)
    compose={'services':{},'networks':{'mesh':{},'data':{'internal':True}},'volumes':{}}
    for name in ('mariadb','clickhouse','valkey'):
        if name=='mariadb' and args.postgres:
            compose['services']['postgres']=pg.service(credentials)
            if args.pg_short_checkpoints:
                compose['services']['postgres']['command']=['postgres','-c','checkpoint_timeout=30s']
            if args.pg_open_datasync:
                compose['services']['postgres']['command']=['postgres','-c','wal_sync_method=open_datasync']
            compose['volumes']['postgres-data']={}
            continue
        service={key:services[name][key] for key in ('image','command','environment') if key in services[name]}
        service['networks']=['data']
        service['volumes']=[]
        for volume in services[name].get('volumes',[]):
            volume=dict(volume)
            if volume['type']=='volume':
                volume['source']=name+'-data';compose['volumes'][name+'-data']={}
            if volume['type']=='bind' and 'mariadb-init' in volume['source']:volume['source']=str(init)
            if volume['type']=='bind' and volume['target']=='/etc/valkey/users.acl':volume['source']=str(acl)
            service['volumes'].append(volume)
        if name=='mariadb':service['environment']|={'MYSQL_ROOT_PASSWORD':credentials['root'],'MYSQL_PASSWORD':secrets.token_hex(24)}
        if name=='mariadb' and args.mariadb_redo_mib:
            service['command']=(service.get('command') or [])+[f'--innodb-log-file-size={args.mariadb_redo_mib}M']
        if name=='mariadb' and args.mariadb_buffer_mib:
            service['command']=(service.get('command') or [])+[f'--innodb-buffer-pool-size={args.mariadb_buffer_mib}M']
        if name=='clickhouse':service['environment']['CLICKHOUSE_PASSWORD']=credentials['ch']
        if name=='valkey':service['command']+=['--latency-monitor-threshold','1']
        compose['services'][name]=service
    identities={
        'spiffe://sandbox/ssp':{'Caller':'ssp','Tenant':TENANT,'Scopes':['audiences:resolve']},
        'spiffe://sandbox/operator':{'Caller':'operator','Tenant':TENANT,'Scopes':['audiences:resolve','snapshots:read','snapshots:write','identity:revoke','retention:run']},
        'spiffe://sandbox/other':{'Caller':'other','Tenant':str(uuid.uuid4()),'Scopes':['audiences:resolve','snapshots:read']},
    }
    ports={'ssp':8080,'dspa':8081,'dspb':18081,'dmp':8082,'console':8083}
    (root/'journal-volume').mkdir()
    (root/'assets').mkdir()
    for name,source in [('ssp','ssp'),('dspa','dsp'),('dspb','dsp'),('dmp','dmp'),('console','console')]:
        identity='operator' if name=='console' else name
        env=dict(services[source]['environment'])|{
            'OPENADS_DEPLOYMENT_PROFILE':'shared',
            'OPENADS_TLS_CERT_FILE':'/tls/cert.pem','OPENADS_TLS_KEY_FILE':'/tls/key.pem','OPENADS_TLS_CA_FILE':'/tls/ca.pem',
            'SSP_DB_HOST':'mariadb','DSP_DB_HOST':'mariadb','SSP_DB_PASSWORD':credentials['ssp_db'],'DSP_DB_PASSWORD':credentials['dsp_db'],
            'CLICKHOUSE_ADDR':'clickhouse:9000','CLICKHOUSE_PASSWORD':credentials['ch'],
            'VALKEY_ADDR':'valkey:6379','DSP_VALKEY_ADDR':'valkey:6379',
            'SSP_VALKEY_PASSWORD':credentials['ssp_cache'],'DSP_VALKEY_PASSWORD':credentials['dsp_cache'],'DMP_VALKEY_PASSWORD':credentials['dmp_cache'],
            'SSP_ADMIN_TOKEN':credentials['ssp_admin'],'DSP_ADMIN_TOKEN':credentials['dsp_admin'],'DMP_ADMIN_TOKEN':credentials['dmp_admin'],
            'SSP_INTERNAL_TOKEN':credentials['ssp_internal'],'DMP_INTERNAL_TOKEN':credentials['internal'],
            'DSP_LEASE_TOKEN_KEY':credentials['lease_key'],'SSP_TOKEN_KEY':credentials['token_key'],'SSP_SUBJECT_HMAC_KEY':credentials['hmac_key'],
            'SSP_INTERNAL_URL':'https://ssp:8080','DSP_URL':'https://dspa:8081','DMP_URL':'https://dmp:8082',
            'DSP_SETTLEMENT_CACHE_EPOCH':base,
            'OPENADS_ASSET_STORE_ROOT':'/assets',
            'SSP_ADMIN_URL':'https://ssp:8080','DSP_ADMIN_URL':'https://dspa:8081','DMP_ADMIN_URL':'https://dmp:8082',
        }
        if source=='dsp':env['DSP_BASE_NOTICE_URL']=notice_url(name,args.concentrated_notices)
        if source=='console':env['OPENADS_TLS_ALLOWED_PEERS']='spiffe://sandbox/operator'
        if source!='console':
            peers={'dmp':['ssp','operator','other'],'ssp':['operator','dspa','dspb'],'dsp':['operator','ssp','dspa','dspb']}[source]
            env['OPENADS_TLS_ALLOWED_PEERS']=','.join('spiffe://sandbox/'+p for p in peers)
        if name=='dmp':env|={'DMP_MTLS_IDENTITIES':json.dumps(identities),'DMP_REVOCATION_JOURNAL_DIR':'/journal/records'}
        allowed=set(services[source]['environment'])|{'OPENADS_DEPLOYMENT_PROFILE','OPENADS_TLS_CERT_FILE','OPENADS_TLS_KEY_FILE','OPENADS_TLS_CA_FILE','OPENADS_TLS_ALLOWED_PEERS'}
        if source=='dsp':allowed|={'DSP_VALKEY_USER','DSP_VALKEY_PASSWORD'}
        if source=='ssp' and args.smooth_outbox:
            allowed.add('SSP_SMOOTH_BILLABLE_OUTBOX')
            env['SSP_SMOOTH_BILLABLE_OUTBOX']='true'
        if source=='dsp' and args.isolate_win_pool:
            allowed.add('DSP_ISOLATE_WIN_POOL')
            env['DSP_ISOLATE_WIN_POOL']='true'
        if source=='dmp':allowed|={'DMP_MTLS_IDENTITIES','DMP_REVOCATION_JOURNAL_DIR'}
        if source in ('ssp','dsp'):allowed.add('OPENADS_ASSET_STORE_ROOT')
        env={key:value for key,value in env.items() if key in allowed}
        if args.postgres and source in ('ssp','dsp'):
            env.update(OPENADS_EXPERIMENT_DB='postgres')
            env[source.upper()+'_DB_HOST']='postgres'
            env[source.upper()+'_DB_PORT']='5432'
        if source=='ssp':assert 'DSP_DB_PASSWORD' not in env and 'DMP_ADMIN_TOKEN' not in env and 'DSP_LEASE_TOKEN_KEY' not in env
        if source=='dsp':assert env['DSP_VALKEY_PASSWORD']==credentials['dsp_cache'] and 'CLICKHOUSE_PASSWORD' not in env and 'SSP_TOKEN_KEY' not in env
        mounts=[{'type':'bind','source':str(root/'certs'/identity),'target':'/tls','read_only':True},
                {'type':'bind','source':str(root/'assets'),'target':'/assets','read_only':source!='dsp'}]
        if source not in ('ssp','dsp'):mounts=[v for v in mounts if v['target']!='/assets']
        if name=='dmp':mounts.append({'type':'bind','source':str(root/'journal-volume'),'target':'/journal'})
        compose['services'][name]={'image':f'openads-i8-{source}:{args.image_tag}','networks':['mesh'] if source=='console' else ['mesh','data'],
            'user':f'{os.getuid()}:{os.getgid()}',
            'environment':env,'ports':[f'127.0.0.1:{ports[name]}:{8083 if source=="console" else 8080 if source=="ssp" else 8082 if source=="dmp" else 8081}'],'volumes':mounts}
    composefile=root/'compose.json';composefile.write_text(json.dumps(compose,indent=2))
    dc=['docker','compose','-p',base,'-f',str(composefile)]
    routing='concentrated-dspb' if args.concentrated_notices else 'per-instance'
    report={'database_engine':db_service,'smooth_outbox':args.smooth_outbox,'isolate_win_pool':args.isolate_win_pool,'revision':manifest['revision'],'notice_routing':routing,'acceptance_profile':args.acceptance_profile,'steps':[],'passed':False}
    def record(step,**details):
        report['steps'].append({'step':step,'at':datetime.datetime.now(datetime.timezone.utc).isoformat(),**details})
        (root/'report.json').write_text(json.dumps(report,indent=2)+'\n');print(step,flush=True)
    def container(service):return run(dc+['ps','-aq',service],text=True).strip()
    def dexec(service,*arguments,**options):return run(['docker','exec','-i',container(service),*arguments],**options)
    def sql(query,timeout=30):
        if args.postgres:return pg.observe(dexec,query,timeout)
        return dexec('mariadb','sh','-c','MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mariadb -uroot -NB',input=query.encode(),timeout=timeout).decode().strip()
    def ch(query,service='clickhouse',data=None):return dexec(service,'clickhouse-client','--query',query,**({'input':data} if data is not None else {}))
    def diagnostic():
        # Read the operator-only secret inside the container, never in argv/logs.
        script='task_cache_diagnostic_secret=$(awk \'$1=="user" && $2=="diagnostic" {for(i=1;i<=NF;i++) if(substr($i,1,1)==">") print substr($i,2)}\' /etc/valkey/users.acl); export REDISCLI_AUTH="$task_cache_diagnostic_secret"; exec valkey-cli --user diagnostic --json "$@"'
        def command(*args):return dexec('valkey','sh','-c',script,'sh',*args,timeout=5).decode()
        return {'valkey_latency_events':json.loads(command('LATENCY','LATEST')),'valkey_info':command('INFO','all'),
                'valkey_latency_history':{event:json.loads(command('LATENCY','HISTORY',event)) for event in ('command','expire-cycle','fork')}}
    contexts={}
    for name in ('operator','ssp','other','rogue'):
        ctx=ssl.create_default_context(cafile=str(ca/'ca.pem'));ctx.minimum_version=ssl.TLSVersion.TLSv1_3
        ctx.load_cert_chain(root/'certs'/name/'cert.pem',root/'certs'/name/'key.pem');contexts[name]=ctx
    contexts['none']=ssl.create_default_context(cafile=str(ca/'ca.pem'))
    def api(service,path,body=None,identity='operator',token=None,expected=(200,),headers=None):
        env=compose['services']['dmp' if service.startswith('dmp') else service]['environment']
        if token is None:
            token=credentials['dmp_admin'] if service.startswith('dmp') else credentials['ssp_admin'] if service=='ssp' else credentials['dsp_admin']
        request=urllib.request.Request(f'https://127.0.0.1:{ports.get(service,8082)}'+path,
            data=None if body is None else json.dumps(body).encode(),headers={'Content-Type':'application/json','Authorization':'Bearer '+token}|(headers or {}))
        try:
            with urllib.request.urlopen(request,context=contexts[identity],timeout=10) as response:status=response.status;raw=response.read()
        except urllib.error.HTTPError as error:status=error.code;raw=error.read()
        if status not in expected:raise RuntimeError(f'{service} {path}: status {status}, expected {expected}')
        try:return json.loads(raw) if raw else {}
        except json.JSONDecodeError:return {}
    def metrics(service):
        request=urllib.request.Request(f'https://127.0.0.1:{ports[service]}/metrics')
        with urllib.request.urlopen(request,context=contexts['operator'],timeout=3) as response:lines=response.read().decode().splitlines()
        return {line.split()[0]:float(line.split()[1]) for line in lines if line and not line.startswith('#') and len(line.split())==2 and '_bucket{' not in line}
    def ready(service,path="/readyz"):
        last_error=None
        for _ in range(100):
            try:api(service,path);return
            except (OSError,RuntimeError) as error:last_error=error;time.sleep(.3)
        raise RuntimeError(service+' readiness deadline exceeded') from last_error
    def wait_data():
        for _ in range(120):
            try:
                sql('SELECT COUNT(*) FROM dsp_db.tenant;');ch('SELECT COUNT(*) FROM dmp.dmp_snapshot_import');return
            except subprocess.CalledProcessError:time.sleep(.5)
        raise RuntimeError('data readiness deadline exceeded')
    try:
        run(dc+['up','-d',db_service,'clickhouse','valkey'])
        if args.postgres:pg.initialize(dexec,credentials)
        wait_data()
        if args.postgres:
            settings = pg.psql(dexec,'postgres',"""SELECT name,setting FROM pg_settings
                WHERE name IN ('checkpoint_timeout','wal_sync_method','fsync','synchronous_commit','full_page_writes');""")
            actual = dict(row.split('\t') for row in settings.splitlines())
            report['postgres_settings'] = actual
            if any(actual.get(k) != 'on' for k in ('fsync','synchronous_commit','full_page_writes')):
                raise RuntimeError('PostgreSQL durability settings changed')
            if args.pg_short_checkpoints and actual.get('checkpoint_timeout') != '30':
                raise RuntimeError('unexpected PostgreSQL checkpoint timeout')
            if args.pg_open_datasync and actual.get('wal_sync_method') != 'open_datasync':
                raise RuntimeError('unexpected PostgreSQL WAL sync method')
            report['postgres_version']=pg.psql(dexec,'postgres','SHOW server_version;')
        else:
            actual_buffer=int(sql("SELECT @@innodb_buffer_pool_size;"))
            if args.mariadb_buffer_mib and actual_buffer!=args.mariadb_buffer_mib*1024*1024:
                raise RuntimeError('MariaDB buffer pool override not applied')
            report['mariadb_buffer_bytes']=actual_buffer
            redo,flush=map(int,sql('SELECT @@innodb_log_file_size,@@innodb_flush_log_at_trx_commit;').split())
            if args.mariadb_redo_mib and (redo!=args.mariadb_redo_mib*1024*1024 or flush!=1):
                raise RuntimeError('unexpected redo log or durability configuration')
            report.update(mariadb_redo_bytes=redo,innodb_flush_log_at_trx_commit=flush)
        run(dc+['run','--rm','--no-deps','dmp','--initialize-revocation-journal'])
        run(dc+['up','-d','--no-deps','ssp','dspa','dspb','dmp','console'])
        # SSP needs its first manifest before readyz; fixture waits healthz first.
        for service in ('dspa','dspb'):ready(service,'/healthz')
        ready('dmp')
        wrapper=root/'bin';wrapper.mkdir()
        curl=wrapper/'curl'
        curl.write_text('#!/bin/sh\nexec '+shlex.join(['/usr/bin/curl','--cacert',str(ca/'ca.pem'),'--cert',str(root/'certs/operator/cert.pem'),'--key',str(root/'certs/operator/key.pem')])+' "$@"\n');curl.chmod(0o700)
        fixture=root/'fixture.json'
        with (root/'filled-path.log').open('w') as log:
            subprocess.run(['bash',str(REPO/'ssp/scripts/filled-path.sh')],env=os.environ|{
                'PATH':str(wrapper)+os.pathsep+os.environ['PATH'],'SSP_BASE_URL':'https://127.0.0.1:8080','DSP_BASE_URL':'https://127.0.0.1:8081',
                'SSP_ADMIN_TOKEN':credentials['ssp_admin'],'DSP_ADMIN_TOKEN':credentials['dsp_admin'],
                'SSP_DSP_BID_URL':'https://dspa:8081/openrtb2/bid','SSP_DSP_CALLBACK_HOST':'dspb' if args.concentrated_notices else 'dspa',
                'FILLED_PATH_FIXTURE_FILE':str(fixture),'FILLED_PATH_SITE_DOMAIN':base+'.test',
            },stdout=log,stderr=subprocess.STDOUT,check=True,timeout=150,cwd=REPO)
        for service in ('ssp','dspa','dspb'):ready(service)
        for service,source in [('ssp','ssp'),('dspa','dsp'),('dspb','dsp'),('dmp','dmp'),('console','console')]:
            digest=dexec(service,'sha256sum','/'+source).decode().split()[0]
            assert digest==manifest['files']['bin/'+source]
        record('verified-immutable-runtime-identities',revision=manifest['revision'])
        record('mutual-TLS-filled-path',sdk_billable=1,supply_billable=1,callback_instance='DSP B' if args.concentrated_notices else 'DSP A')
        for identity in ('none','rogue'):
            try:api('dmp','/healthz',identity=identity)
            except (ssl.SSLError,urllib.error.URLError,ConnectionError):pass
            else:raise RuntimeError('unauthorized TLS peer accepted')
        for service in ('ssp','dspa','dspb','dmp'):
            try:
                with urllib.request.urlopen(f'http://127.0.0.1:{ports[service]}/healthz',timeout=2) as response:
                    if response.status==200:raise RuntimeError('plaintext bypass accepted')
            except (urllib.error.HTTPError,urllib.error.URLError,ConnectionError):pass
        api('dmp','/internal/v1/snapshots',{},identity='ssp',expected=(403,))
        api('dmp','/admin/v1/namespaces',identity='ssp',expected=(403,))
        api('dmp','/internal/v1/publications',identity='other',expected=(403,))
        record('TLS-and-role-refusals',missing_certificate=True,same_CA_wrong_role=True,plaintext=True,borrowed_operator_token=True,cross_tenant=True)
        # Console has only its operator leaf mounted; exercise its real TLS backend.
        api('console','/api/dsp/admin/v1/advertisers')
        try:api('console','/api/dmp/internal/v1/snapshots',{},identity='ssp')
        except (ssl.SSLError,urllib.error.URLError,ConnectionError):pass
        else:raise RuntimeError('SSP borrowed Console operator identity')
        record('console-TLS-backend')
        # Probe knows storage IPs but has only the mesh attachment.
        probe=base+'-probe'
        run(['docker','run','-d','--name',probe,'--network',base+'_mesh','--entrypoint','/bin/sh','alpine:3.24.4','-c','sleep 1200'])
        try:
            assert subprocess.run(['docker','exec',probe,'wget','-q','-T','3','-O','/dev/null','http://console:8083/api/dmp/admin/v1/namespaces'],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode!=0
            for service,port in [(db_service,5432 if args.postgres else 3306),('clickhouse',9000),('valkey',6379)]:
                inspect=json.loads(run(['docker','inspect',container(service)]))[0]
                assert not inspect['HostConfig']['PortBindings']
                ip=inspect['NetworkSettings']['Networks'][base+'_data']['IPAddress']
                assert subprocess.run(['docker','exec',probe,'nc','-z','-w','2',ip,str(port)],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode!=0
        finally:run(['docker','rm','-f',probe])
        for operation in [('GET','dsp:foreign'),('ACL','GETUSER','dsp'),('CONFIG','GET','*'),('LATENCY','LATEST'),('FLUSHALL',)]:
            result=dexec('valkey','valkey-cli','--no-auth-warning','--user','ssp','--pass',credentials['ssp_cache'],*operation).decode()
            assert 'NOPERM' in result
        result=dexec('valkey','valkey-cli','--no-auth-warning','--user','dsp','--pass',credentials['dsp_cache'],'LATENCY','LATEST').decode()
        assert 'NOPERM' in result
        record('storage-network-isolation',cross_domain_key_denied=True,ACL_admin_denied=True,config_admin_denied=True,flush_denied=True,credentials_scoped_per_service=True)
        fixture=json.loads(fixture.read_text())
        def bid(service):
            host=fixture['origin'].removeprefix('https://')
            request={'id':uuid.uuid4().hex,'imp':[{'id':'1','banner':{'w':728,'h':90}}],'site':{'domain':host,'page':fixture['origin']+'/test'},'cur':['USD'],'tmax':80}
            for _ in range(30):
                response=api(service,'/openrtb2/bid',request)
                if response.get('seatbid'):return request,response['seatbid'][0]['bid'][0]
                time.sleep(.2)
            raise RuntimeError('replica did not bid')
        request,offer=bid('dspa')
        body={'event_id':uuid.uuid4().hex,'source_event_key':secrets.token_hex(32),'auction_id':request['id'],
            'imp_id':offer['impid'],'bid_id':offer['id'],'reservation_ref':offer['ext']['reservation_ref'],
            'amount_micros':fixture['amount_micros'],'currency':'USD'}
        before=int(sql("SELECT COUNT(*) FROM dsp_db.advertiser_spend_ledger WHERE entry_type='billable';"))
        api('dspb','/rtb/v1/billable/'+offer['id'],body,expected=(204,))
        api('dspb','/rtb/v1/billable/'+offer['id'],body,expected=(204,))
        after=int(sql("SELECT COUNT(*) FROM dsp_db.advertiser_spend_ledger WHERE entry_type='billable';"))
        assert after==before+1
        old_owners=sql('SELECT DISTINCT owner_instance FROM dsp_db.budget_lease WHERE runtime_managed;').split()
        run(dc+['kill','-s','SIGKILL','dspa'])
        run(dc+['up','-d','--no-deps','--force-recreate','dspa'])
        ready('dspa');bid('dspa');bid('dspb')
        new_owners=sql('SELECT DISTINCT owner_instance FROM dsp_db.budget_lease WHERE runtime_managed;').split()
        assert len(new_owners)==len(old_owners)+1
        assert int(sql('SELECT COUNT(*) FROM dsp_db.budget_account WHERE spent_micros+leased_micros>budget_limit_micros;'))==0
        # Same old receipt remains idempotent across the replacement.
        api('dspb','/rtb/v1/billable/'+offer['id'],body,expected=(204,))
        assert int(sql("SELECT COUNT(*) FROM dsp_db.advertiser_spend_ledger WHERE entry_type='billable';"))==after
        grants=sql('SELECT budget_scope,SUM(held_micros),SUM(amount_micros),COUNT(DISTINCT owner_instance) FROM dsp_db.budget_lease WHERE runtime_managed GROUP BY budget_scope;')
        record('real-replica-cross-owner-and-replacement',spent_delta=after-before,owners_before=len(old_owners),owners_after=len(new_owners),budget_upper_bound_violations=0,grant_scopes=grants)
        # A separate funded fixture keeps the capacity gate independent of the
        # deliberately small budget used for replica risk allocation above.
        performance_fixture=root/'performance-fixture.json'
        with (root/'performance-fixture.log').open('w') as log:
            subprocess.run(['bash',str(REPO/'ssp/scripts/filled-path.sh')],env=os.environ|{
                'PATH':str(wrapper)+os.pathsep+os.environ['PATH'],'SSP_BASE_URL':'https://127.0.0.1:8080','DSP_BASE_URL':'https://127.0.0.1:18081',
                'SSP_ADMIN_TOKEN':credentials['ssp_admin'],'DSP_ADMIN_TOKEN':credentials['dsp_admin'],
                'SSP_DSP_BID_URL':'https://dspb:8081/openrtb2/bid','SSP_DSP_CALLBACK_HOST':'dspb',
                'FILLED_PATH_FIXTURE_FILE':str(performance_fixture),'FILLED_PATH_SITE_DOMAIN':base+'-perf.test',
                'FILLED_PATH_DAILY_BUDGET_MICROS':'10000000000','FILLED_PATH_LIFETIME_BUDGET_MICROS':'100000000000',
            },stdout=log,stderr=subprocess.STDOUT,check=True,timeout=150,cwd=REPO)
        fixture=json.loads(performance_fixture.read_text())
        for endpoint in api('ssp','/admin/v1/dsp-endpoints'):
            api('dspa','/admin/v1/ssp/creative-registry/sync',{'dsp_endpoint_id':endpoint['id']},expected=(200,))
        for role in ('dspa','dspb'):
            _,proof=bid(role)
            assert proof['burl'].startswith(notice_url(role,args.concentrated_notices)+'/')
        # Keep the same 300 QPS release gate with native workload TLS.
        sender=root/'sdk-load'
        subprocess.run(['go','build','-o',str(sender),'./ssp/scripts/sdk-load'],cwd=REPO,check=True)
        tls_env=os.environ|{'OPENADS_TLS_CA_FILE':str(ca/'ca.pem'),
            'OPENADS_TLS_CERT_FILE':str(root/'certs/operator/cert.pem'),'OPENADS_TLS_KEY_FILE':str(root/'certs/operator/key.pem')}
        spec=importlib.util.spec_from_file_location('shared_capacity',REPO/'deployments/scripts/shared-capacity.py')
        capacity=importlib.util.module_from_spec(spec);spec.loader.exec_module(capacity)
        duration = 60 * args.sustained if args.sustained else 20
        summary=capacity.measure(root,manifest['revision'],fixture,sender,tls_env,
            {service:container(service) for service in ('ssp','dspa','dspb','dmp','console',db_service,'valkey','clickhouse')},metrics,sql,duration,routing,diagnostic=diagnostic,profile=args.acceptance_profile)
        observation=json.loads((root/'capacity-report.json').read_text())
        metric_deltas={svc:{key:value-observation['metrics_before'][svc].get(key,0) for key,value in values.items()}
                       for svc,values in observation['metrics_after'].items()}
        (root/'TLS-component-metrics.json').write_text(json.dumps(metric_deltas,indent=2)+'\n')
        record('TLS-capacity-observation',outcomes=observation['load']['outcomes'],p99_ms=summary['operation_p99_ms'],components=metric_deltas)
        record('TLS-300-QPS-release-gate',actual_primary_writes=summary['primary_writes'],accepted_impressions=summary['accepted_impressions'],
               p95_ms=summary['operation_p95_ms'],p99_ms=summary['operation_p99_ms'],both_ledger_deltas=summary['both_ledger_deltas'],duration_seconds=duration)
        if args.rotate_certificates:
            spec=importlib.util.spec_from_file_location('certificate_rotation',REPO/'deployments/scripts/certificate-rotation.py')
            rotation=importlib.util.module_from_spec(spec);spec.loader.exec_module(rotation)
            previous_impression=None
            def rotation_state(full=False):
                return capacity.soak.database_snapshot(argparse.Namespace(sql=sql),fixture,TENANT,full=full)
            def rotation_drain():
                deadline=time.monotonic()+60
                while True:
                    state=rotation_state()
                    assert not state['budget_errors'] and not state['underflow'] and not state['quarantined']
                    if not state['pending']:return
                    assert time.monotonic()<deadline
                    time.sleep(.25)
            def rotation_probe():
                nonlocal previous_impression
                rotation_drain();before=rotation_state(full=True)
                duplicates=0
                if previous_impression is not None:
                    replay=api('ssp','/sdk/v1/impressions',previous_impression,expected=(200,))
                    assert replay['status']=='duplicate';duplicates+=1
                for no_fill in range(30):
                    sdk=api('ssp','/sdk/v1/ad-requests',{'placement_id':fixture['placement'],'slot':{'id':'rotation','width':728,'height':90},
                        'page':{'origin':fixture['origin'],'path':'/rotation'}},headers={'Origin':fixture['origin']})
                    if sdk.get('status')=='filled':break
                    assert sdk.get('status')=='no_fill' and sdk.get('diagnostics',{}).get('outcome')=='no_fill'
                    time.sleep(.2)
                else:raise RuntimeError('rotation filled-path readiness failed')
                impression={'event_token':sdk['ad']['event_token'],'event_id':uuid.uuid4().hex,'occurred_at':datetime.datetime.now(datetime.timezone.utc).isoformat()}
                assert api('ssp','/sdk/v1/impressions',impression,expected=(202,))['status']=='accepted'
                assert api('ssp','/sdk/v1/impressions',impression,expected=(200,))['status']=='duplicate'
                duplicates+=1;rotation_drain();after=rotation_state(full=True)
                assert all(after[key]-before[key]==(fixture['amount_micros'] if key.endswith('micros') else 1)
                           for key in ('payable_count','payable_micros','spend_count','spend_micros'))
                assert not after['budget_spent_errors']
                previous_impression=impression
                return {'accepted':1,'duplicate':duplicates,'both_ledger_count_delta':1,'both_ledger_micros_delta':fixture['amount_micros'],
                        'budget_errors':after['budget_errors'],'underflow':after['underflow'],'quarantined':after['quarantined'],'readiness_no_fill':no_fill}
            result=rotation.exercise(root,manifest['revision'],dc,ports,contexts,api,ready,rotation_probe)
            record('certificate-rotation',**result)
        # Seed two known members, then back up BEFORE accepting the revocation.
        for resource,body in [('namespaces',{'id':NAMESPACE,'display_name':'I8','hashing_algorithm':'hmac-sha256','subject_key_version':1,'retention_months':3}),
                ('providers',{'id':PROVIDER,'display_name':'I8','namespace':NAMESPACE,'license_version':'sandbox-v1'}),
                ('segments',{'id':SEGMENT,'provider_id':PROVIDER,'name':SEGMENT})]:
            api('dmp','/admin/v1/'+resource,body,expected=(201,409))
        revoked,control=secrets.token_hex(32),secrets.token_hex(32)
        checksum=hashlib.sha256(''.join(f'{value}\t1\t{SEGMENT}\n' for value in sorted([revoked,control])).encode()).hexdigest()
        snapshot=api('dmp','/internal/v1/snapshots',{'provider_id':PROVIDER,'namespace':NAMESPACE,'schema_version':1,'source_version':base,'expected_rows':2,'expected_checksum':checksum},expected=(201,))['snapshot_id']
        api('dmp',f'/internal/v1/snapshots/{snapshot}/rows',{'rows':[{'subject_token':token,'subject_key_version':1,'segment_ids':[SEGMENT]} for token in (revoked,control)]})
        api('dmp',f'/internal/v1/snapshots/{snapshot}/verify',{})
        api('dmp',f'/internal/v1/snapshots/{snapshot}/publish',{})
        def resolve(token):
            return api('dmp','/internal/v1/audiences:resolve',{'tenant_id':TENANT,'namespace':NAMESPACE,'provider_id':PROVIDER,'subject_token':token},identity='ssp')
        assert len(resolve(revoked)['segments'])==1 and len(resolve(control)['segments'])==1
        api('dmp','/internal/v1/audiences:resolve',{'tenant_id':str(uuid.uuid4()),'namespace':NAMESPACE,'provider_id':PROVIDER,'subject_token':control},identity='ssp',expected=(403,))
        run(dc+['stop','dmp'])
        backupdir=root/'backup-data';backupdir.mkdir()
        tables=ch('SHOW TABLES FROM dmp').decode().split()
        for table in tables:
            assert re.fullmatch('[a-zA-Z0-9_]+',table)
            (backupdir/(table+'.native')).write_bytes(ch('SELECT * FROM dmp.'+table+' FORMAT Native'))
        backup=root/'baseline.tar.gz'
        with tarfile.open(backup,'w:gz') as archive:archive.add(backupdir,arcname='tables')
        shutil.rmtree(backupdir)
        backup_time=datetime.datetime.now(datetime.timezone.utc).isoformat()
        assert int(ch("SELECT COUNT(*) FROM dmp.dmp_membership_snapshot WHERE subject_token='"+revoked+"'").decode())==1
        run(dc+['up','-d','--no-deps','dmp']);ready('dmp')
        revoke_id=str(uuid.uuid4())
        revoke_body={'revocation_id':revoke_id,'namespace':NAMESPACE,'subject_tokens':[{'token':revoked,'key_version':1}]}
        api('dmp','/internal/v1/identity:revoke',revoke_body,expected=(202,))
        first_received=ch("SELECT min(received_at) FROM dmp.dmp_identity_revocation WHERE revocation_id='"+revoke_id+"'").decode().strip()
        api('dmp','/internal/v1/identity:revoke',revoke_body,expected=(202,))
        assert len(resolve(revoked).get('segments') or [])==0
        api('dmp','/internal/v1/retention:run',{})
        state=api('dmp','/internal/v1/identity-revocations/'+revoke_id)
        assert state['physical_delete_status']=='completed'
        run(dc+['stop','dmp','clickhouse'])
        recovery=root/'recovery-journal';shutil.copytree(root/'journal-volume/records',recovery)
        seal={'backup_created_at':backup_time,'backup_sha256':hashlib.sha256(backup.read_bytes()).hexdigest(),
              'journal_sha256':hashlib.sha256((recovery/'journal.json').read_bytes()).hexdigest()}
        (root/'restore-seal.json').write_text(json.dumps(seal,indent=2)+'\n')
        verify_restore(seal,backup,recovery/'journal.json')
        record('baseline-before-revocation-source-offline',baseline_members=2,accepted_revocations_after_backup=1,journal_entries=len(json.loads((recovery/'journal.json').read_text())['payload']['entries']))
        # Restore fresh ClickHouse AND fresh deny cache, so the original gate cannot mask missing replay.
        for service in ('clickhouse','valkey'):
            restored=json.loads(json.dumps(compose['services'][service]))
            for volume in restored['volumes']:
                if volume['type']=='volume':volume['source']=service+'-restore-data';compose['volumes'][service+'-restore-data']={}
            compose['services'][service+'-restore']=restored
        dmp_restore=json.loads(json.dumps(compose['services']['dmp']))
        dmp_restore['environment']|={'CLICKHOUSE_ADDR':'clickhouse-restore:9000','VALKEY_ADDR':'valkey-restore:6379','DMP_REVOCATION_JOURNAL_DIR':'/journal'}
        dmp_restore['volumes']=[v for v in dmp_restore['volumes'] if v['target']!='/journal']+[{'type':'bind','source':str(recovery),'target':'/journal'}]
        compose['services']['dmp-restore']=dmp_restore
        composefile.write_text(json.dumps(compose,indent=2))
        run(dc+['up','-d','--no-deps','clickhouse-restore','valkey-restore'])
        for _ in range(120):
            try:ch('SHOW TABLES FROM dmp',service='clickhouse-restore');break
            except subprocess.CalledProcessError:time.sleep(.5)
        unpack=root/'unpack';unpack.mkdir()
        with tarfile.open(backup) as archive:archive.extractall(unpack,filter='data')
        for table in tables:
            raw=(unpack/'tables'/(table+'.native')).read_bytes()
            if raw:ch('INSERT INTO dmp.'+table+' FORMAT Native',service='clickhouse-restore',data=raw)
        assert int(ch("SELECT COUNT(*) FROM dmp.dmp_membership_snapshot WHERE subject_token='"+revoked+"'",service='clickhouse-restore').decode())==1
        assert int(ch('SELECT COUNT(*) FROM dmp.dmp_identity_revocation',service='clickhouse-restore').decode())==0
        verify_restore(seal,backup,recovery/'journal.json')
        run(dc+['up','-d','--no-deps','dmp-restore']);ready('dmp')
        assert len(resolve(revoked).get('segments') or [])==0 and len(resolve(control)['segments'])==1
        restored_received=ch("SELECT min(received_at) FROM dmp.dmp_identity_revocation WHERE revocation_id='"+revoke_id+"'",service='clickhouse-restore').decode().strip()
        assert first_received==restored_received
        assert int(ch("SELECT COUNT(*) FROM dmp.dmp_membership_snapshot WHERE subject_token='"+revoked+"'",service='clickhouse-restore').decode())==0
        record('independent-incremental-restore',source_ClickHouse_stopped=True,fresh_deny_cache=True,revoked_segments=0,control_segments=1,restored_revoked_physical_rows=0,original_received_time_preserved=True)
        # A corrupt/missing journal must fail before a new DMP listener is ready.
        run(dc+['stop','dmp-restore'])
        journal=recovery/'journal.json';original=journal.read_bytes()
        negative=[]
        for kind in ('corrupt','missing'):
            if kind=='corrupt':journal.write_bytes(b'{}')
            else:journal.unlink()
            run(dc+['up','-d','--no-deps','dmp-restore']);time.sleep(1)
            state=json.loads(run(['docker','inspect',container('dmp-restore')]))[0]['State']
            assert not state['Running'] and state['ExitCode']!=0
            negative.append(kind)
            journal.write_bytes(original);journal.chmod(0o600)
        record('recovery-fails-closed',rejected=negative)
        report['passed']=True
    finally:
        try:
            with (root/'services.log').open('wb') as log:
                captured=subprocess.run(dc+['logs','--no-color','--timestamps'],stdout=log,stderr=subprocess.STDOUT,timeout=120)
            report['service_logs_captured']=captured.returncode==0
        except (OSError,subprocess.TimeoutExpired):
            report['service_logs_captured']=False
        if not report['service_logs_captured']:report['passed']=False
        (root/'report.json').write_text(json.dumps(report,indent=2)+'\n')
        subprocess.run(dc+['stop'],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    if not report['passed']:raise SystemExit(1)


if __name__=='__main__':main()
