#!/usr/bin/env python3
"""Observe Valkey latency/persistence metadata; never export keys or command payloads."""
import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import subprocess
import time

SCRIPT=r'''
task_cache_secret=$(awk '$1=="user" && $2=="dsp" {for(i=1;i<=NF;i++) if(substr($i,1,1)==">") print substr($i,2)}' /etc/valkey/users.acl)
export VALKEYCLI_AUTH="$task_cache_secret"
export REDISCLI_AUTH="$task_cache_secret"
exec valkey-cli --user dsp --json "$@"
'''


def command(container,*args):
    result=subprocess.check_output(["docker","exec",container,"sh","-c",SCRIPT,"sh",*args],text=True,stderr=subprocess.DEVNULL,timeout=8)
    return result if args[0]=="INFO" else json.loads(result)


def numeric_info(value):
    fields={}
    for line in value.splitlines():
        if ":" in line:
            key,item=line.split(":",1)
            if key in {"latest_fork_usec","rdb_bgsave_in_progress","rdb_last_bgsave_time_sec","rdb_changes_since_last_save","expired_keys","expire_cycle_cpu_milliseconds","used_memory","used_memory_rss","total_commands_processed"}:
                fields[key]=int(item)
    return fields


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--container",required=True)
    parser.add_argument("--report",type=Path,required=True)
    parser.add_argument("--interval",type=int,default=5)
    args=parser.parse_args()
    if args.interval<1 or args.report.exists():parser.error("positive interval and a new report path required")
    report={"started_at":datetime.now(timezone.utc).isoformat(),"samples":[],"errors":[]}
    original=command(args.container,"CONFIG","GET","latency-monitor-threshold")
    report["original_latency_threshold_ms"]=original[1] if isinstance(original,list) else original["latency-monitor-threshold"]
    if command(args.container,"CONFIG","SET","latency-monitor-threshold","1")!="OK":raise RuntimeError("latency monitoring unavailable")
    try:
        while True:
            started=time.monotonic()
            running=subprocess.check_output(["docker","inspect",args.container,"--format","{{.State.Running}}"],text=True).strip()
            if running!="true":break
            try:
                state={}
                for section in ("stats","persistence","memory"):state.update(numeric_info(command(args.container,"INFO",section)))
                report["samples"].append({"at":datetime.now(timezone.utc).isoformat(),"state":state,
                    "events":command(args.container,"LATENCY","LATEST"),"observation_seconds":round(time.monotonic()-started,6)})
            except (subprocess.SubprocessError,ValueError,TypeError) as error:
                report["errors"].append({"at":datetime.now(timezone.utc).isoformat(),"error_type":type(error).__name__})
            temporary=args.report.with_suffix(args.report.suffix+".tmp")
            temporary.write_text(json.dumps(report,indent=2)+"\n");temporary.replace(args.report)
            time.sleep(max(0,args.interval-(time.monotonic()-started)))
    finally:
        report["finished_at"]=datetime.now(timezone.utc).isoformat()
        try:command(args.container,"CONFIG","SET","latency-monitor-threshold",str(report["original_latency_threshold_ms"]))
        except (subprocess.SubprocessError,ValueError,TypeError):pass  # Owned sandbox may already be stopped.
        args.report.write_text(json.dumps(report,indent=2)+"\n")


if __name__=="__main__":main()
