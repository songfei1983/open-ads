#!/usr/bin/env python3
"""Exercise old/new application rollback and fresh-volume backup restore locally."""
import argparse
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import time
import urllib.request


def command(args, **kwargs):
    return subprocess.check_output(args, **kwargs)


def wait(args):
    for _ in range(160):
        if subprocess.run(args, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0:
            return
        time.sleep(.5)
    raise RuntimeError('service readiness deadline exceeded')


def capture_logs(root, names):
    for name in names:
        with (root / (name + '.container.log')).open('wb') as output:
            try:
                subprocess.run(['docker', 'logs', '--timestamps', name], stdout=output,
                               stderr=subprocess.STDOUT, timeout=20, check=False)
            except (OSError, subprocess.TimeoutExpired):
                output.write(b'\nContainer log capture unavailable\n')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--old', type=Path, required=True)
    parser.add_argument('--new', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--label', required=True)
    args = parser.parse_args()
    if not re.fullmatch('[a-z0-9-]{1,25}', args.label):
        parser.error('invalid label')
    args.output.mkdir(mode=0o700, parents=True, exist_ok=False)
    root = args.output.resolve()
    os.umask(0o077)
    artifacts = {}
    for name, source in [('old',args.old),('new',args.new)]:
        artifact = source/'release.tar.gz'
        expected = (source/'SHA256SUMS').read_text().split()[0]
        assert hashlib.sha256(artifact.read_bytes()).hexdigest() == expected
        target = root/name
        target.mkdir()
        with tarfile.open(artifact) as archive:
            archive.extractall(target, filter='data')
        manifest = json.loads((target/'manifest.json').read_text())
        for file, digest in manifest['files'].items():
            assert hashlib.sha256((target/file).read_bytes()).hexdigest() == digest
        artifacts[name] = manifest
    base = 'openads-i8-release-'+args.label
    compose = ['docker','compose','-p',base,'-f','deployments/docker-compose.yml']
    config = json.loads(command(compose+['config','--format','json']))['services']
    tokens = {f'{s.upper()}_ADMIN_TOKEN':config[s]['environment'][f'{s.upper()}_ADMIN_TOKEN'] for s in ('ssp','dsp','dmp')}
    owned = []
    app = base+'-app'
    results = {'artifacts':{k:{f:v[f] for f in ('revision','tree','target','toolchain')} for k,v in artifacts.items()},'steps':[]}
    def record(step, **details):
        results['steps'].append({'step':step,'at':datetime.datetime.now(datetime.timezone.utc).isoformat(),**details})
        (root/'report.json').write_text(json.dumps(results, indent=2)+'\n')
        print(step, flush=True)
    def docker(*args, **kwargs): return command(['docker',*args], **kwargs)
    def sql(query, database='ssp_db', container=None):
        return docker('exec','-i',container or base+'-mariadb','sh','-c',
            'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mariadb -uroot --binary-as-hex -NB '+database,
            input=query.encode())
    def start_data(suffix=''):
        for service in ('mariadb','valkey','clickhouse'):
            name = base+'-'+service+suffix
            subprocess.run(['docker','compose','-p',base+suffix,'-f','deployments/docker-compose.yml','run','-d','--no-deps','--name',name,service], check=True, stdout=subprocess.DEVNULL)
            owned.append(name)
        wait(['docker','exec',base+'-mariadb'+suffix,'sh','-c','MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NBe "SELECT COUNT(*) FROM dsp_db.tenant"'])
        wait(['docker','exec',base+'-clickhouse'+suffix,'clickhouse-client','--query','SELECT COUNT(*) FROM dmp.dmp_snapshot_import'])
    def stop_apps():
        # SIGTERM releases owned reservations; wait until processes exit before backup.
        docker('exec',app,'sh','-c','for p in /tmp/ssp.pid /tmp/dsp.pid /tmp/dmp.pid; do [ ! -f "$p" ] || kill -TERM "$(cat "$p")"; done')
        wait(['docker','exec',app,'sh','-c',
            'for p in /tmp/ssp.pid /tmp/dsp.pid /tmp/dmp.pid; do [ ! -f "$p" ] || ! kill -0 "$(cat "$p")" 2>/dev/null || exit 1; done'])
        docker('rm','-f',app)
        owned.remove(app)
    def start_apps(version, suffix=''):
        docker('run','--rm','-d','--name',app,'--user',f'{os.getuid()}:{os.getgid()}',
            '--network',base+suffix+'_default','-v',str(root)+':/probe',
            '-p','127.0.0.1:8080:8080','-p','127.0.0.1:8081:8081','-p','127.0.0.1:8082:8082',
            '--entrypoint','/bin/sh','valkey/valkey:7.2-alpine','-c','sleep 7200')
        owned.append(app)
        (root/'assets').mkdir(exist_ok=True)
        for service in ('dmp','dsp','ssp'):
            environment = config[service]['environment'] | {
                'SSP_DB_HOST':base+'-mariadb'+suffix,'DSP_DB_HOST':base+'-mariadb'+suffix,
                'CLICKHOUSE_ADDR':base+'-clickhouse'+suffix+':9000','VALKEY_ADDR':base+'-valkey'+suffix+':6379',
                'DSP_VALKEY_ADDR':base+'-valkey'+suffix+':6379','DSP_URL':'http://127.0.0.1:8081',
                'DMP_URL':'http://127.0.0.1:8082','DSP_BASE_NOTICE_URL':'http://127.0.0.1:8081',
                'SSP_INTERNAL_URL':'http://127.0.0.1:8080','OPENADS_ASSET_STORE_ROOT':'/probe/assets',
                # A cold cache receives an explicit new epoch after storage restoration.
                'DSP_SETTLEMENT_CACHE_EPOCH':base+suffix or base}
            flags = [value for k,v in environment.items() for value in ('-e',f'{k}={v}')]
            docker('exec','-d',*flags,app,'sh','-c',
                f'/probe/{version}/bin/{service} >>/probe/{service}.log 2>&1 & echo $! >/tmp/{service}.pid; wait')
        for port in (8080,8081,8082): wait(['curl','-fsS',f'http://127.0.0.1:{port}/healthz'])
        record('start-'+version+suffix)
    def api(service,path,body=None):
        request=urllib.request.Request('http://127.0.0.1:'+str({'ssp':8080,'dsp':8081}[service])+path,
            data=None if body is None else json.dumps(body).encode(),headers={
                'Authorization':'Bearer '+tokens[service.upper()+'_ADMIN_TOKEN'],'Content-Type':'application/json'})
        with urllib.request.urlopen(request, timeout=10) as response: return json.load(response)
    def drain(suffix=''):
        for _ in range(120):
            pending = int(sql('SELECT COUNT(*) FROM ssp_billable_outbox WHERE published_at IS NULL;',container=base+'-mariadb'+suffix))
            if not pending: return
            time.sleep(.25)
        raise RuntimeError('outbox did not drain')
    def ch_facts(suffix=''):
        answer={}
        for table in docker('exec',base+'-clickhouse'+suffix,'clickhouse-client','--query','SHOW TABLES FROM dmp').decode().split():
            data=docker('exec',base+'-clickhouse'+suffix,'clickhouse-client','--query','SELECT * FROM dmp.'+table+' ORDER BY tuple(*) FORMAT JSONEachRow')
            answer[table]={'rows':len(data.splitlines()),'sha256':hashlib.sha256(data).hexdigest()}
        return answer
    def facts(suffix=''):
        tables={'ssp_db':('publisher_payable_ledger','publisher_payable_audit'),
                'dsp_db':('advertiser_spend_ledger','advertiser_spend_audit')}
        # Inspect actual table names rather than silently omitting an audit table.
        answer={}
        for database,names in tables.items():
            available=sql('SHOW TABLES;',database,base+'-mariadb'+suffix).decode().split()
            for table in names:
                if table not in available:
                    raise RuntimeError('missing financial table')
                data=sql('SELECT * FROM '+table+';',database,base+'-mariadb'+suffix)
                rows=sorted(data.splitlines())
                answer[database+'.'+table]={'rows':len(rows),'sha256':hashlib.sha256(b'\n'.join(rows)).hexdigest()}
        return answer
    try:
        start_data()
        start_apps('old')
        with (root/'fixture.log').open('w') as output:
            subprocess.run(['bash','ssp/scripts/filled-path.sh'],env=os.environ|tokens,stdout=output,stderr=subprocess.STDOUT,check=True,timeout=150)
        # A partial reversal must survive upgrade, rollback and restore byte-for-byte.
        for service,path,suffix in [('ssp','publisher-payable',':reversal'),('dsp','spend-ledger','/reversal')]:
            entry=next(v for v in api(service,'/admin/v1/'+path+'?limit=50') if v['entry_type']=='billable')
            api(service,'/admin/v1/'+path+'/'+entry['entry_id']+suffix,{'amount_micros':100,'reason':'I8 recovery drill'})
        with (root/'dmp-integration.log').open('w') as output:
            subprocess.run(['bash','dmp/scripts/integration.sh'],stdout=output,stderr=subprocess.STDOUT,check=True,timeout=120)
        drain()
        stop_apps()
        before=facts()
        # Backups contain credentials and pseudonymous data; stay in the private directory.
        dump=docker('exec',base+'-mariadb','sh','-c','MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mariadb-dump -uroot --single-transaction --hex-blob --databases ssp_db dsp_db')
        (root/'database.sql').write_bytes(dump)
        ch_before=ch_facts()
        ch=base+'-clickhouse'
        tables=docker('exec',ch,'clickhouse-client','--query','SHOW TABLES FROM dmp').decode().split()
        for table in tables:
            assert re.fullmatch('[a-zA-Z0-9_]+',table)
            (root/(table+'.native')).write_bytes(docker('exec',ch,'clickhouse-client','--query','SELECT * FROM dmp.'+table+' FORMAT Native'))
        import shutil
        shutil.copytree(root/'assets',root/'assets-backup')
        record('quiescent-backup',facts=before,sql_sha256=hashlib.sha256(dump).hexdigest(),clickhouse=ch_before)
        assert ch_facts()==ch_before
        start_apps('new')
        assert facts()==before
        with (root/'new-fixture.log').open('w') as output:
            subprocess.run(['bash','ssp/scripts/filled-path.sh'],env=os.environ|tokens,stdout=output,stderr=subprocess.STDOUT,check=True,timeout=150)
        drain()
        upgraded=facts()
        assert upgraded['ssp_db.publisher_payable_ledger']['rows']==before['ssp_db.publisher_payable_ledger']['rows']+2
        assert upgraded['dsp_db.advertiser_spend_ledger']['rows']==before['dsp_db.advertiser_spend_ledger']['rows']+2
        stop_apps()
        start_apps('old')
        assert facts()==upgraded
        record('compatible-application-rollback',facts=upgraded)
        stop_apps()
        # Stop every source datastore; recovery must not reach the originals.
        for service in ('mariadb','clickhouse','valkey'): docker('stop',base+'-'+service)
        start_data('-restore')
        docker('exec','-i',base+'-mariadb-restore','sh','-c','MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mariadb -uroot',input=dump)
        for table in tables:
            if not (root/(table+'.native')).stat().st_size:
                continue
            docker('exec','-i',base+'-clickhouse-restore','clickhouse-client','--query','INSERT INTO dmp.'+table+' FORMAT Native',input=(root/(table+'.native')).read_bytes())
        shutil.rmtree(root/'assets')
        shutil.copytree(root/'assets-backup',root/'assets')
        assert facts('-restore')==before
        assert ch_facts('-restore')==ch_before
        record('clickhouse-restored-facts-match',clickhouse=ch_before)
        start_apps('new','-restore')
        assert facts('-restore')==before
        with (root/'restored-fixture.log').open('w') as output:
            subprocess.run(['bash','ssp/scripts/filled-path.sh'],env=os.environ|tokens,stdout=output,stderr=subprocess.STDOUT,check=True,timeout=150)
        drain('-restore')
        assert int(sql('SELECT COUNT(*) FROM budget_account WHERE spent_micros+leased_micros>budget_limit_micros;', 'dsp_db',base+'-mariadb-restore'))==0
        record('fresh-volume-restore-with-source-offline',facts=facts('-restore'))
        results['passed']=True
    finally:
        results.setdefault('passed',False)
        (root/'report.json').write_text(json.dumps(results,indent=2)+'\n')
        if not results['passed']:
            capture_logs(root, owned)
        for name in reversed(owned): subprocess.run(['docker','stop',name],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    if not results['passed']: raise SystemExit(1)


if __name__=='__main__': main()
