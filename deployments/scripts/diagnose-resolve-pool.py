#!/usr/bin/env python3
"""Paired 300 QPS store experiment; never release acceptance."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import time

REPO=Path(__file__).resolve().parents[2]


def parse_sample(output):
    lines=[line for line in output.splitlines() if line.startswith('BenchmarkResolve300QPSCapacity/')]
    if len(lines)!=1:raise ValueError('missing unique paced benchmark result')
    fields=lines[0].split()
    if fields[1]!='6000':raise ValueError('paced benchmark requires exactly 6000 calls')
    metrics={fields[i+1]:float(fields[i]) for i in range(2,len(fields),2)}
    if metrics.get('dispatched')!=6000 or not 0<=metrics['p95-ms']<=metrics['p99-ms']<2000:
        raise ValueError('invalid paced dispatch or latency result')
    return {'dispatched_in_window':6000,'p95_ms':metrics['p95-ms'],'p99_ms':metrics['p99-ms']}


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output',type=Path,required=True);parser.add_argument('--label',required=True)
    parser.add_argument('--arch',choices=('arm64','amd64'),required=True);args=parser.parse_args()
    root=args.output.resolve()
    if root.is_relative_to(REPO) or not re.fullmatch('[a-z0-9-]{1,25}',args.label):parser.error('private external output and isolated label required')
    os.umask(0o077);root.mkdir(mode=0o700,parents=True,exist_ok=False)
    name='openads-i9-pool-'+args.label;owned=False
    report={'diagnostic':True,'passed':False,'completed':False,'target_qps':300,'window_seconds':20,'samples':[]}
    def run(command,**kwargs):return subprocess.run(command,check=True,**kwargs)
    def sql(query):return subprocess.check_output(['docker','exec',name,'clickhouse-client','--multiquery','--query',query],text=True)
    try:
        if subprocess.check_output(['docker','ps','-aq','--filter','name=^/'+name+'$']).strip():raise RuntimeError('pool experiment name already exists')
        environment=os.environ|{'CGO_ENABLED':'0','GOOS':'linux','GOARCH':args.arch}
        with (root/'build.log').open('wb') as log:
            run(['go','test','-c','-o',root/'store.test','./dmp/internal/dmp/snapshot'],cwd=REPO,env=environment,stdout=log,stderr=subprocess.STDOUT)
        report['benchmark_sha256']=hashlib.sha256((root/'store.test').read_bytes()).hexdigest()
        report['revision']=subprocess.check_output(['git','rev-parse','HEAD'],cwd=REPO,text=True).strip()
        report['target_arch']=args.arch
        fixture=root/'test-root/fixtures/identity';fixture.mkdir(parents=True)
        (root/'test-root/dmp/internal/dmp/snapshot').mkdir(parents=True)
        shutil.copyfile(REPO/'fixtures/identity/subject_tokens.json',fixture/'subject_tokens.json')
        command=['docker','run','--rm','-d','--name',name,'--network','none','--tmpfs','/var/lib/clickhouse:rw,size=1g',
                 '-e','CLICKHOUSE_DB=dmp','-e','CLICKHOUSE_USER=dmp_user','-e','CLICKHOUSE_PASSWORD=dmp_clickhouse_password','-v',str(root)+':/probe']
        for path in sorted((REPO/'dmp/migrations').glob('*.up.sql')):command+=['-v',str(path)+':/docker-entrypoint-initdb.d/'+path.name+':ro']
        with (root/'container-id').open('wb') as log:run(command+['clickhouse/clickhouse-server:24.3-alpine'],stdout=log)
        owned=True
        for _ in range(160):
            ready=subprocess.run(['docker','exec',name,'clickhouse-client','--query','SELECT count() FROM dmp.dmp_snapshot_import'],capture_output=True)
            if ready.returncode==0 and subprocess.check_output(['docker','exec',name,'cat','/proc/1/comm']).strip().startswith(b'clickhouse'):break
            time.sleep(.5)
        else:raise RuntimeError('pool experiment database not ready')
        tables=sql('SHOW TABLES FROM dmp').splitlines()
        if not tables or any(not re.fullmatch('dmp_[a-z_]+',table)for table in tables):raise RuntimeError('unexpected experiment schema')
        reset=';'.join('TRUNCATE TABLE dmp.'+table+' SYNC'for table in tables)+';'
        sql('SYSTEM STOP MERGES')
        for iteration in range(1,7):
            for capacity in ((4,8)if iteration%2 else(8,4)):
                sql(reset+'SYSTEM FLUSH LOGS;TRUNCATE TABLE system.query_log SYNC;')
                path=root/f'round-{iteration}-pool-{capacity}.log'
                with path.open('wb') as log:
                    run(['docker','exec','-w','/probe/test-root/dmp/internal/dmp/snapshot','-e','DMP_CLICKHOUSE_TEST_ADDR=127.0.0.1:9000',name,
                         '/probe/store.test','-test.run','^$','-test.bench',f'^BenchmarkResolve300QPSCapacity/pool_{capacity}$',
                         '-test.benchtime','6000x','-test.cpu','4','-test.count','1'],stdout=log,stderr=subprocess.STDOUT)
                sample=parse_sample(path.read_text());sql('SYSTEM FLUSH LOGS')
                profile=json.loads(sql("SELECT count() AS queries,sum(ProfileEvents['UserTimeMicroseconds']+ProfileEvents['SystemTimeMicroseconds']) AS cpu_us,quantileExact(.99)(query_duration_ms) AS p99_ms FROM system.query_log WHERE type='QueryFinish' AND is_initial_query=1 AND log_comment='resolve-paced-pool-"+str(capacity)+"' FORMAT JSONEachRow"))
                report['samples'].append(sample|{'round':iteration,'capacity':capacity,'query_profile':profile,'raw_sha256':hashlib.sha256(path.read_bytes()).hexdigest()})
                (root/'report.json').write_text(json.dumps(report,indent=2)+'\n')
                print(f'pool diagnostic round={iteration} capacity={capacity} p95_ms={sample["p95_ms"]} p99_ms={sample["p99_ms"]}',flush=True)
        report['completed']=True
    finally:
        if owned:
            try:
                with (root/'container.log').open('wb') as log:
                    try:subprocess.run(['docker','logs','--timestamps',name],stdout=log,stderr=subprocess.STDOUT,timeout=30,check=False)
                    except (OSError,subprocess.TimeoutExpired):log.write(b'\nContainer diagnostics unavailable\n')
            finally:subprocess.run(['docker','rm','-f',name],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,timeout=30,check=True)
        (root/'report.json').write_text(json.dumps(report,indent=2)+'\n')


if __name__=='__main__':main()
