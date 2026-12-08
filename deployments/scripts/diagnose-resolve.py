#!/usr/bin/env python3
"""Measure a fixed DMP candidate; diagnostics never grant release acceptance."""
import argparse
import datetime
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import signal
import subprocess
import sys
import time
import traceback

REPO=Path(__file__).resolve().parents[2]


def now():return datetime.datetime.now(datetime.timezone.utc).isoformat()


def process_sample(pid, proc=Path('/proc')):
    path=proc/str(pid)
    raw=(path/'stat').read_text();parts=raw[raw.rfind(')')+2:].split()
    scheduler=list(map(int,(path/'schedstat').read_text().split()))
    return {'pid':pid,'start_ticks':int(parts[19]),'cpu_ticks':int(parts[11])+int(parts[12]),
            'main_thread_runtime_ns':scheduler[0],'main_thread_runqueue_wait_ns':scheduler[1],'main_thread_schedules':scheduler[2]}


def discover_processes(base, environment):
    found={}
    for suffix in ('app','clickhouse','valkey','mariadb'):
        result=subprocess.run(['docker','top',base+'-'+suffix,'-eo','pid,comm'],env=environment,capture_output=True,text=True,timeout=5)
        for line in result.stdout.splitlines()[1:]:
            fields=line.split()
            if len(fields)==2 and fields[0].isdigit() and fields[1] in ('clickhouse','clickhouse-serv','clickhouse-server','dmp','dsp','ssp','sdk-load','warmup-sender','valkey-server','mariadbd'):
                found['clickhouse' if fields[1].startswith('clickhouse') else fields[1]]=int(fields[0])
    return found


def diagnostic_result(child, revision):
    expected={'sdk','bid','bid-no-match','resolve','resolve-hit','resolve-miss','resolve-revoked'}
    if (child.get('revision')!=revision or child.get('diagnostic') is not True
            or child.get('diagnostic_completed') is not True or child.get('passed') is not False
            or child.get('component_latency_profile')!='dmp-relaxed' or set(child.get('scenarios',{}))!=expected
            or any(value.get('written_in_window')!=6000 or value.get('semantic_checks_passed') is not True
                   or value.get('diagnostic') is not True for value in child['scenarios'].values())):
        raise RuntimeError('diagnostic coverage incomplete')
    return {'diagnostic_completed':True,'scenarios':child['scenarios']}


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--revision',required=True);parser.add_argument('--label',required=True)
    parser.add_argument('--output',type=Path,required=True);parser.add_argument('--arch',choices=('arm64','amd64'),required=True)
    parser.add_argument('--pool-experiment',action='store_true',help='append six paired fixed-rate store experiments, without changing production capacity')
    args=parser.parse_args();root=args.output.resolve()
    if not re.fullmatch('[0-9a-f]{40}',args.revision) or not re.fullmatch('[a-z0-9-]{1,25}',args.label) or root.is_relative_to(REPO):
        parser.error('use a full revision, fresh label and private output outside repository')
    os.umask(0o077);root.mkdir(mode=0o700,parents=True,exist_ok=False)
    report={'schema_version':1,'gate_set':'I9-DMP-diagnostic','diagnostic':True,'passed':False,'status':'running',
            'candidate':{'revision':args.revision},'pending_milestones':['I9-03','I9-04'],'release_approved':False,
            'started_at':now(),'component_latency_profile':'dmp-relaxed'}
    def write():(root/'report.json').write_text(json.dumps(report,indent=2)+'\n')
    write()
    allowed=('PATH','HOME','TMPDIR','GOCACHE','GOMODCACHE','GOPATH','DOCKER_HOST','DOCKER_CONTEXT','DOCKER_CONFIG',
             'SSL_CERT_FILE','SSL_CERT_DIR','HTTP_PROXY','HTTPS_PROXY','NO_PROXY')
    environment={key:os.environ[key]for key in allowed if key in os.environ}
    environment.update(GOTOOLCHAIN='go1.27.4',GOENV='off',GOFLAGS='',PYTHONDONTWRITEBYTECODE='1')
    base='openads-i9-components-'+args.label;process=None;started=False
    try:
        if platform.system()!='Linux':raise RuntimeError('resource diagnostic requires native Linux')
        actual=subprocess.check_output(['git','rev-parse','HEAD'],cwd=REPO,env=environment,text=True).strip()
        if actual!=args.revision:raise RuntimeError('checkout differs from fixed diagnostic revision')
        subprocess.run(['git','diff','--quiet','HEAD'],cwd=REPO,env=environment,check=True)
        for command in (['docker','ps','-aq'],['docker','volume','ls','-q'],['docker','network','ls','-q']):
            if subprocess.check_output(command+['--filter','label=com.docker.compose.project='+base],env=environment).strip():
                raise RuntimeError('diagnostic project already exists')
        if subprocess.check_output(['docker','ps','-aq','--filter','name=^/'+base+'-app$'],env=environment).strip():
            raise RuntimeError('diagnostic app name already exists')
        print('diagnostic build: running',flush=True)
        release=root/'candidate'
        with (root/'build.log').open('wb') as log:
            subprocess.run([sys.executable,REPO/'deployments/scripts/build-release.py','--revision',args.revision,
                            '--arch',args.arch,'--output',release],cwd=REPO,env=environment,stdout=log,stderr=subprocess.STDOUT,check=True)
        print('diagnostic components: running',flush=True)
        with (root/'components.log').open('wb') as log,(root/'resources.jsonl').open('w') as samples:
            process=subprocess.Popen([sys.executable,REPO/'deployments/scripts/component-sandbox.py','--release',release,
                '--label',args.label,'--output',root/'components','--latency-profile','dmp-relaxed','--resolve-diagnostic'],
                cwd=REPO,env=environment,stdout=log,stderr=subprocess.STDOUT,start_new_session=True)
            started=True;pids={};identities={};last_discovery=last_progress=0;sample_count=0;sample_errors=0
            report['clock_ticks_per_second']=os.sysconf('SC_CLK_TCK')
            while process.poll() is None:
                tick=time.monotonic()
                if tick-last_discovery>=5:
                    try:
                        found=discover_processes(base,environment)
                        identities={name:identity for name,identity in identities.items() if found.get(name)==pids.get(name)}
                        pids=found
                    except (OSError,subprocess.TimeoutExpired):sample_errors+=1
                    last_discovery=tick
                row={'at':now(),'host_cpu_ticks':list(map(int,Path('/proc/stat').read_text().splitlines()[0].split()[1:9])),
                     'processes':{}}
                for name,pid in pids.items():
                    try:
                        state=process_sample(pid)
                        if name not in identities:identities[name]=state['start_ticks']
                        if identities[name]==state['start_ticks']:row['processes'][name]=state
                    except (OSError,ValueError,IndexError):sample_errors+=1
                samples.write(json.dumps(row)+'\n');samples.flush();sample_count+=1
                if tick-last_progress>=60:print('diagnostic resource samples='+str(sample_count),flush=True);last_progress=tick
                time.sleep(.5)
            if process.returncode:raise RuntimeError('diagnostic component execution failed')
        child=json.loads((root/'components/report.json').read_text());report.update(diagnostic_result(child,args.revision))
        if args.pool_experiment:
            with (root/'pool-experiment.log').open('wb') as log:
                subprocess.run([sys.executable,REPO/'deployments/scripts/diagnose-resolve-pool.py','--output',root/'pool',
                                '--label',args.label,'--arch',args.arch],cwd=REPO,env=environment,stdout=log,stderr=subprocess.STDOUT,check=True)
            pool=json.loads((root/'pool/report.json').read_text())
            if pool.get('completed') is not True or pool.get('passed') is not False or len(pool.get('samples',[]))!=12:
                raise RuntimeError('paired pool diagnostic incomplete')
            report['pool_experiment']=pool
        report.update(status='diagnostic-completed',resource_sample_count=sample_count,resource_sample_errors=sample_errors,
                      resource_processes=sorted(pids),component_report_sha256=hashlib.sha256((root/'components/report.json').read_bytes()).hexdigest())
    except (Exception,KeyboardInterrupt):
        report['status']='failed'
        with (root/'diagnostic-error.log').open('a') as log:traceback.print_exc(file=log)
    finally:
        if process is not None and process.poll() is None:
            try:os.killpg(process.pid,signal.SIGINT)
            except ProcessLookupError:pass
            try:process.wait(timeout=30)
            except subprocess.TimeoutExpired:os.killpg(process.pid,signal.SIGKILL);process.wait()
        if started:
            with (root/'cleanup.log').open('wb') as log:
                try:
                    subprocess.run(['docker','rm','-f',base+'-app'],env=environment,stdout=log,stderr=subprocess.STDOUT,timeout=30,check=False)
                    cleaned=subprocess.run(['docker','compose','-p',base,'-f',REPO/'deployments/docker-compose.yml','down','--remove-orphans'],
                        cwd=REPO,env=environment,stdout=log,stderr=subprocess.STDOUT,timeout=90,check=False)
                    if cleaned.returncode:report['status']='failed'
                except (OSError,subprocess.TimeoutExpired):report['status']='failed';log.write(b'\nDiagnostic cleanup failed\n')
        report['finished_at']=now();write()
    print('DMP diagnostic '+report['status']+'; formal acceptance remains pending',flush=True)
    return 0 if report['status']=='diagnostic-completed' else 1


if __name__=='__main__':sys.exit(main())
