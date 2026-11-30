#!/usr/bin/env python3
"""Run smoke and 30-minute sustained tests in fresh, owned sandbox containers."""
import datetime
import json
import os
from pathlib import Path
import subprocess
import tempfile
import sys
import time
import re


def main():
    label = sys.argv[1]
    if not re.fullmatch(r'[a-z0-9-]{1,40}',label):
        raise RuntimeError('use a unique lowercase sandbox label')
    base = 'open-ads-i8-soak-' + label
    result_dir = Path('/tmp') / (base + '-'+datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%d'))
    result_dir.mkdir(exist_ok=False)
    compose=['docker','compose','-p',base,'-f','deployments/docker-compose.yml']
    app=base+'-applications'
    services=('mariadb','valkey','clickhouse')
    owned=[]
    log_reader=None
    log_collector=None
    config=json.loads(subprocess.check_output(compose+['config','--format','json']))
    tokens={f'{s.upper()}_ADMIN_TOKEN':config['services'][s]['environment'][f'{s.upper()}_ADMIN_TOKEN'] for s in ('ssp','dsp','dmp')}
    tokens['DMP_INTERNAL_TOKEN']=config['services']['dmp']['environment']['DMP_INTERNAL_TOKEN']
    
    def docker(*args):
        return subprocess.check_output(['docker',*args],text=True).strip()
    
    def wait_command(args, limit=70):
        deadline=time.monotonic()+limit
        while time.monotonic()<deadline:
            if subprocess.run(args,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL).returncode==0:
                return
            time.sleep(.5)
        raise RuntimeError("dependent service did not become ready")
    
    started=datetime.datetime.now(datetime.timezone.utc).isoformat()
    results={}
    with tempfile.TemporaryDirectory(prefix='open-ads-i702-bridge-') as scratch:
        directory=Path(scratch)
        (directory/'assets').mkdir()
        architecture=docker('info','--format','{{.Architecture}}')
        arch={'aarch64':'arm64','x86_64':'amd64'}.get(architecture,architecture)
        try:
            for service in services:
                name=base+'-'+service
                subprocess.run(compose+['run','-d','--no-deps','--name',name,service],
                               stdout=subprocess.DEVNULL,check=True)
                owned.append(name)
            for service in ('ssp','dsp','dmp'):
                subprocess.run(['go','build','-o',str(directory/service),f'./{service}/cmd/{service}'],
                               env=os.environ|{'GOOS':'linux','GOARCH':arch,'CGO_ENABLED':'0'},check=True)
            wait_command(['docker','exec',base+'-mariadb','sh','-c','MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mariadb -uroot -NBe "SELECT COUNT(*) FROM dsp_db.tenant"'])
            wait_command(['docker','exec',base+'-clickhouse','clickhouse-client','--query','SELECT COUNT(*) FROM dmp.dmp_snapshot_import'])
            docker('run','--rm','-d','--name',app,'--network',base+'_default','-v',scratch+':/probe',
                   '-p','127.0.0.1:8080:8080','-p','127.0.0.1:8081:8081','-p','127.0.0.1:8082:8082',
                   '--entrypoint','/bin/sh','valkey/valkey:7.2-alpine','-c','sleep 7200')
            owned.append(app)
    
            for service in ('dmp','dsp','ssp'):
                env=config['services'][service]['environment'] | {
                    'SSP_DB_HOST':base+'-mariadb','DSP_DB_HOST':base+'-mariadb',
                    'CLICKHOUSE_ADDR':base+'-clickhouse:9000','VALKEY_ADDR':base+'-valkey:6379',
                    'DSP_VALKEY_ADDR':base+'-valkey:6379',
                    'DSP_URL':'http://127.0.0.1:8081','DMP_URL':'http://127.0.0.1:8082',
                    'DSP_BASE_NOTICE_URL':'http://127.0.0.1:8081','SSP_INTERNAL_URL':'http://127.0.0.1:8080',
                    'OPENADS_ASSET_STORE_ROOT':'/probe/assets',
                }
                flags=[arg for key,val in env.items() for arg in ('-e',f'{key}={val}')]
                docker('exec','-d',*flags,app,'/bin/sh','-c',f'/probe/{service} >/tmp/{service}.log 2>&1')
            fixture=directory/'fixture.json'
            subprocess.run(['bash','ssp/scripts/filled-path.sh'],env=os.environ|tokens|{
                'FILLED_PATH_FIXTURE_FILE':str(fixture),'FILLED_PATH_SITE_DOMAIN':'i8-soak-'+label+'.test',
                'FILLED_PATH_DAILY_BUDGET_MICROS':'10000000000','FILLED_PATH_LIFETIME_BUDGET_MICROS':'100000000000',
            },stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,check=True,timeout=150)
            environment={'revision':subprocess.check_output(['git','rev-parse','HEAD'],text=True).strip(),
                'docker_memory_bytes':int(docker('info','--format','{{.MemTotal}}')),
                'docker_cpus':int(docker('info','--format','{{.NCPU}}')),'architecture':arch,
                'containers':owned,'placement':__import__('json').loads(fixture.read_text())['placement']}
            (result_dir/'environment.json').write_text(json.dumps(environment,indent=2)+'\n')
            journal=result_dir/'settlement-timings.jsonl.gz'
            log_reader=subprocess.Popen(['docker','exec',app,'tail','-n','+1','-f','/tmp/dsp.log'],stdout=subprocess.PIPE,stderr=subprocess.DEVNULL)
            log_collector=subprocess.Popen([sys.executable,'ssp/scripts/settlement-latency.py','collect','--journal',str(journal)],stdin=log_reader.stdout)
            log_reader.stdout.close()
            for name,duration,warmup,interval in [('smoke',20,2,2),('formal',1800,120,10)]:
                print('Starting',name,'duration',duration,flush=True)
                command=['python3','ssp/scripts/soak-load.py','--fixture',str(fixture),
                    '--mariadb-container',base+'-mariadb','--app-container',app,
                    '--containers',*owned,'--duration',str(duration),'--warmup',str(warmup),
                    '--sample-interval',str(interval),'--report',str(result_dir/(name+'.json'))]
                code=subprocess.run(command,env=os.environ|tokens|{'PYTHONDONTWRITEBYTECODE':'1'},timeout=duration+warmup+240).returncode
                results[name]=code
                if code: raise RuntimeError(name+' did not pass')
            print('All sustained windows passed',flush=True)
        finally:
            (result_dir/'environment-run.json').write_text(json.dumps({'started_at':started,
                'finished_at':datetime.datetime.now(datetime.timezone.utc).isoformat(),'outcomes':results},indent=2)+'\n')
            if log_reader is not None:
                time.sleep(2)  # Let the one-second log follower consume the final acknowledgements.
            for container in reversed(owned):
                subprocess.run(['docker','stop',container],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            if log_reader is not None:
                log_reader.wait(timeout=15)
                log_collector.wait(timeout=15)
                if log_collector.returncode:
                    raise RuntimeError('settlement timing collection failed')
                for name in ('smoke','formal'):
                    if (result_dir/(name+'.json')).exists():
                        subprocess.run([sys.executable,'ssp/scripts/settlement-latency.py','summarize','--journal',str(journal),
                            '--report',str(result_dir/(name+'.json')),'--output',str(result_dir/(name+'-settlement-latency.json'))],check=True)

if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        print(f"sandbox operation failed (exit {error.returncode}); inspect the owned sandbox report", file=sys.stderr)
        raise SystemExit(1)
    except (RuntimeError, OSError, IndexError) as error:
        print(f"sandbox failed: {type(error).__name__}; use a unique label and inspect its report", file=sys.stderr)
        raise SystemExit(1)
