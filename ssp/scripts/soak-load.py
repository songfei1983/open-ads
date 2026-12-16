#!/usr/bin/env python3
"""Manual sustained SDK -> impression -> outbox test in an isolated local sandbox."""
import argparse
from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import time
import uuid

spec = importlib.util.spec_from_file_location("release_load", Path(__file__).with_name("release-load.py"))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


def stop_remote_load(container, remote):
    # PID reuse must never terminate a service or another test's process.
    script = r'''
if [ ! -s "$1/load.pid" ]; then exit 0; fi
read -r pid < "$1/load.pid"
case "$pid" in ''|*[!0-9]*) exit 2;; esac
owned() {
  [ -r "/proc/$pid/cmdline" ] && [ "$(tr '\000' '\n' < "/proc/$pid/cmdline" | head -n 1)" = "$1/sdk-load" ]
}
if ! owned "$1"; then exit 0; fi
kill -TERM "$pid" || exit 2
for attempt in 1 2 3 4 5; do
  if ! owned "$1"; then exit 0; fi
  sleep 1
done
kill -KILL "$pid" || exit 2
sleep 1
if owned "$1"; then exit 2; fi
'''
    result=subprocess.run(["docker","exec",container,"sh","-c",script,"sh",remote],capture_output=True,timeout=10)
    if result.returncode: raise RuntimeError("owned load process did not stop")


def database_snapshot(sandbox, fixture, tenant, *, full=False):
    tenant = release.id_literal(uuid.UUID(tenant).hex)
    line = release.id_literal(uuid.UUID(fixture["line_item"]).hex)
    placement = release.id_literal(uuid.UUID(fixture["placement"]).hex)
    # Terminal non-deliveries keep published_at NULL; use its index during load.
    # Full baseline/final checks still scan every status to detect inconsistent rows.
    unpublished = "" if full else " AND published_at IS NULL"
    queries = ["SET TRANSACTION ISOLATION LEVEL REPEATABLE READ", "START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY"]
    queries += [f"""SELECT JSON_OBJECT('budget_errors',COUNT(*)) FROM dsp_db.budget_account a
        LEFT JOIN (SELECT tenant_id,line_item_id,budget_scope,period_start,SUM(held_micros) held
                   FROM dsp_db.budget_lease WHERE tenant_id={tenant} AND line_item_id={line} AND runtime_managed
                   GROUP BY tenant_id,line_item_id,budget_scope,period_start) l
        USING(tenant_id,line_item_id,budget_scope,period_start)
        WHERE a.tenant_id={tenant} AND a.line_item_id={line}
          AND (a.spent_micros+a.leased_micros>a.budget_limit_micros OR a.leased_micros<>COALESCE(l.held,0))""",
        f"""SELECT JSON_OBJECT('budget_accounts',JSON_ARRAYAGG(JSON_OBJECT('scope',budget_scope,'period',period_start,
          'limit',budget_limit_micros,'spent',spent_micros,'leased',leased_micros)))
          FROM dsp_db.budget_account WHERE tenant_id={tenant} AND line_item_id={line}""",
        f"""SELECT JSON_OBJECT('underflow',COUNT(*)) FROM dsp_db.dsp_notice_quarantine
          WHERE tenant_id={tenant} AND reason_code='leased_underflow'""",
        f"""SELECT JSON_OBJECT('pending',COUNT(*),'oldest_pending_seconds',COALESCE(TIMESTAMPDIFF(SECOND,MIN(o.occurred_at),UTC_TIMESTAMP()),0))
          FROM ssp_db.ssp_billable_outbox o FORCE INDEX (idx_billable_outbox_observe) WHERE o.tenant_id={tenant} AND o.published_at IS NULL AND o.status IN ('pending','sending')""",
        f"""SELECT JSON_OBJECT('quarantined',COUNT(*)) FROM ssp_db.ssp_billable_outbox
          WHERE tenant_id={tenant}{unpublished} AND status IN ('quarantined','rejected')""",
        "SELECT JSON_OBJECT('db_status',JSON_OBJECTAGG(VARIABLE_NAME,VARIABLE_VALUE)) FROM information_schema.GLOBAL_STATUS WHERE VARIABLE_NAME IN ('THREADS_CONNECTED','THREADS_RUNNING','INNODB_ROW_LOCK_WAITS','INNODB_ROW_LOCK_TIME','INNODB_ROW_LOCK_TIME_MAX')"]
    if full:
        queries += [f"""SELECT JSON_OBJECT('payable_count',COUNT(*),'payable_micros',COALESCE(SUM(p.amount_micros),0))
          FROM ssp_db.publisher_payable_ledger p JOIN ssp_db.ssp_delivery_event e
          ON e.tenant_id=p.tenant_id AND e.event_id=p.source_event_id
          WHERE e.tenant_id={tenant} AND e.placement_id={placement} AND p.entry_type='billable' AND p.currency='USD'""",
          f"""SELECT JSON_OBJECT('spend_count',COUNT(*),'spend_micros',COALESCE(SUM(amount_micros),0))
          FROM dsp_db.advertiser_spend_ledger WHERE tenant_id={tenant} AND line_item_id={line} AND entry_type='billable' AND currency='USD'""",
          f"""SELECT JSON_OBJECT('budget_spent_errors',COUNT(*)) FROM dsp_db.budget_account a
          LEFT JOIN (SELECT l.tenant_id,l.line_item_id,r.budget_scope,r.period_start,SUM(r.actual_amount_micros) spent
            FROM dsp_db.budget_reservation_settlement r JOIN dsp_db.budget_lease l
            ON l.tenant_id=r.tenant_id AND l.lease_id=r.lease_id
            WHERE l.tenant_id={tenant} AND l.line_item_id={line} AND r.outcome='billable'
            GROUP BY l.tenant_id,l.line_item_id,r.budget_scope,r.period_start) s
          USING(tenant_id,line_item_id,budget_scope,period_start)
          WHERE a.tenant_id={tenant} AND a.line_item_id={line} AND a.spent_micros<>COALESCE(s.spent,0)"""]
    queries.append("COMMIT")
    rows = sandbox.sql(";".join(queries)).splitlines()
    result = {}
    for row in rows:
        result.update(json.loads(row))
    return result


def check_result(report, target, amount):
    load, before, after = report["load"], report["baseline"], report["final"]
    billable = load["billable"]
    samples = [s["database"] for s in report["samples"] if "database" in s]
    return {
        "all_sdk_written_in_window": load["written_in_window"] == target and load["sent"] == target,
        "all_impressions_written": billable["impression_written"] == target,
        "all_first_impressions_accepted": load["outcomes"] == {"accepted": target},
        "no_transport_errors": not load["transport_errors"],
		"no_bidder_errors": all(report["metrics_after"]["8080"][key] == report["metrics_before"]["8080"][key] for key in ("open_ads_ssp_dsp_errors_total","open_ads_ssp_dsp_timeouts_total")),
        "sdk_latency": billable["sdk"]["p95_ms"] <= 100 and billable["sdk"]["p99_ms"] <= 100,
        "all_minutes_healthy": all(m["outcomes"].get("accepted",0) == m["sdk"]["count"] and m["sdk"]["p99_ms"]<=100 for m in billable["minutes"]),
        "no_sample_errors": bool(samples) and not report["sample_errors"],
        "budget_invariants": all(s["budget_errors"]==s["underflow"]==0 for s in [before,after,*samples]) and after["budget_spent_errors"]==0,
        "outbox_drained": after["pending"] == 0 and after["quarantined"]==before["quarantined"]==0,
        "payable_reconciled": after["payable_count"]-before["payable_count"]==target and after["payable_micros"]-before["payable_micros"]==target*amount,
        "spend_reconciled": after["spend_count"]-before["spend_count"]==target and after["spend_micros"]-before["spend_micros"]==target*amount,
    }


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--fixture",type=Path,required=True)
    parser.add_argument("--mariadb-container",required=True)
    parser.add_argument("--app-container",required=True,help="three local services share this Linux network namespace")
    parser.add_argument("--containers",nargs="+",required=True,help="owned containers to sample")
    parser.add_argument("--report",type=Path,required=True)
    parser.add_argument("--tenant",default="00000000000000000000000000000001")
    parser.add_argument("--duration",type=int,default=1800)
    parser.add_argument("--warmup",type=int,default=120)
    parser.add_argument("--sample-interval",type=int,default=10)
    parser.add_argument("--drain-timeout",type=int,default=60)
    args=parser.parse_args()
    if args.duration<1 or args.warmup<0 or args.sample_interval<1 or args.drain_timeout<0: parser.error("invalid time window")
    if args.report.exists(): parser.error("choose a new report path to preserve previous evidence")
    args.report.parent.mkdir(parents=True,exist_ok=True)
    fixture=json.loads(args.fixture.read_text())
    sandbox=release.Sandbox(args.mariadb_container)
    report={"status":"failed","source_commit":subprocess.check_output(["git","rev-parse","HEAD"],text=True).strip(),
            "started_at":datetime.now(timezone.utc).isoformat(),"duration_seconds":args.duration,"warmup_seconds":args.warmup,
            "target_qps":300,"samples":[],"sample_errors":[],"checks":{}}
    stop=threading.Event()
    monitor=None
    remote=None
    try:
        release.wait_for_fixture(sandbox,"sdk",fixture)
        release.wait_for_empty_outbox(sandbox,args.drain_timeout)
        architecture=subprocess.check_output(["docker","exec",args.app_container,"uname","-m"],text=True).strip()
        arch={"aarch64":"arm64","x86_64":"amd64"}[architecture]
        with tempfile.TemporaryDirectory(prefix="openads-soak-") as scratch:
            binary=Path(scratch)/"sdk-load"
            subprocess.run(["go","build","-o",str(binary),"./ssp/scripts/sdk-load"],env=os.environ|{"GOOS":"linux","GOARCH":arch,"CGO_ENABLED":"0"},check=True)
            candidate=subprocess.check_output(["docker","exec",args.app_container,"mktemp","-d","/tmp/openads-soak.XXXXXXXX"],text=True).strip()
            if not release.re.fullmatch(r"/tmp/openads-soak\.[A-Za-z0-9]+",candidate): raise RuntimeError("invalid remote scratch directory")
            remote=candidate
            subprocess.run(["docker","cp",str(binary),f"{args.app_container}:{remote}/sdk-load"],check=True,stdout=subprocess.DEVNULL)
            def load(seconds):
                command=["docker","exec",args.app_container,"sh","-c",'echo $$ > "$1"; shift; exec "$@"',"sh",remote+"/load.pid",remote+"/sdk-load","-placement",fixture["placement"],"-origin",fixture["origin"],"-billable","-duration",f"{seconds}s"]
                return json.loads(subprocess.check_output(command,text=True,timeout=seconds+20))
            if args.warmup:
                report["warmup"]=load(args.warmup)
                if report["warmup"]["outcomes"]!={"accepted":300*args.warmup}: raise RuntimeError("warmup did not fill and accept every impression")
            release.wait_for_empty_outbox(sandbox,args.drain_timeout)
            report["baseline"]=database_snapshot(sandbox,fixture,args.tenant,full=True)
            report["metrics_before"]={str(p):sandbox.metrics(p) for p in (8080,8081,8082)}
            required=300*args.duration*fixture["amount_micros"]
            if not report["baseline"]["budget_accounts"] or any(a["limit"]-a["spent"]-a["leased"]<required for a in report["baseline"]["budget_accounts"]): raise RuntimeError("fixture budget cannot cover planned load and current risk")
            def sample():
                observer=release.Sandbox(args.mariadb_container)
                try:
                    while not stop.is_set():
                        started=time.monotonic()
                        intervals={}
                        def observed(name,operation):
                            beginning=datetime.now(timezone.utc).isoformat()
                            tick=time.monotonic()
                            value=operation()
                            intervals[name]={"started_at":beginning,"ended_at":datetime.now(timezone.utc).isoformat(),"seconds":round(time.monotonic()-tick,6)}
                            return value
                        try:
                            metrics=observed("service_metrics",lambda:{str(p):observer.metrics(p) for p in (8080,8081,8082)})
                            for values in metrics.values():
                                if not all(key in values for key in ("open_ads_go_heap_alloc_bytes","open_ads_go_gc_cycles_total","open_ads_go_goroutines")): raise RuntimeError("runtime metrics missing")
                            stats=observed("container_stats",lambda:subprocess.check_output(["docker","stats","--no-stream","--format","{{json .}}",*args.containers],text=True,timeout=8))
                            state=observed("database_snapshot",lambda:database_snapshot(observer,fixture,args.tenant))
                            report["samples"].append({"at":datetime.now(timezone.utc).isoformat(),"metrics":metrics,
                                "database":state,"containers":[json.loads(line) for line in stats.splitlines()],"sampling_seconds":round(time.monotonic()-started,3),"observation_intervals":intervals})
                            current=report["samples"][-1]
                            if current["database"]["budget_errors"] or current["database"]["underflow"] or any(float(c["MemPerc"].rstrip("%"))>=95 for c in current["containers"]):
                                report["safety_stop"]="budget invariant or container memory boundary"
                                subprocess.run(["docker","exec",args.app_container,"sh","-c",'kill -TERM "$(cat "$1")"',"sh",remote+"/load.pid"],check=True,timeout=10)
                                break
                            if len(report["samples"])%6==0: print(f'soak samples={len(report["samples"])} pending={report["samples"][-1]["database"]["pending"]}',flush=True)
                        except Exception as error:
                            report["sample_errors"].append({"at":datetime.now(timezone.utc).isoformat(),"error_type":type(error).__name__,"observation_intervals":intervals})
                        stop.wait(max(0,args.sample_interval-(time.monotonic()-started)))
                finally:
                    for connection in observer.connections.values(): connection.close()
            monitor=threading.Thread(target=sample,daemon=True);monitor.start()
            report["load"]=load(args.duration)
            stop.set();monitor.join(timeout=35)
            if monitor.is_alive(): raise RuntimeError("sampler did not stop")
            report["drain_seconds"]=release.wait_for_empty_outbox(sandbox,args.drain_timeout)
            report["final"]=database_snapshot(sandbox,fixture,args.tenant,full=True)
            report["metrics_after"]={str(p):sandbox.metrics(p) for p in (8080,8081,8082)}
            report["checks"]=check_result(report,300*args.duration,fixture["amount_micros"])
            report["status"]="passed" if all(report["checks"].values()) else "failed"
    except Exception as error:
        report["error_type"]=type(error).__name__
        report["error"]=str(error) if isinstance(error,(RuntimeError,ValueError)) else "test operation failed; inspect local logs"
    finally:
        stop.set()
        if remote:
            try:
                stop_remote_load(args.app_container,remote)
                report["load_stopped"]=True
            except Exception as error:
                report["load_stopped"]=False
                report["stop_error_type"]=type(error).__name__
                report["status"]="failed"
        if monitor: monitor.join(timeout=35)
        if "baseline" in report and "final" not in report and report.get("load_stopped",False):
            try: report["partial_final"]=database_snapshot(sandbox,fixture,args.tenant,full=True)
            except Exception as error: report["final_snapshot_error_type"]=type(error).__name__
        if remote:
            try:
                if not report.get("load_stopped",False): raise RuntimeError("preserve scratch for an unconfirmed process")
                cleanup=subprocess.run(["docker","exec",args.app_container,"rm","-rf","--",remote],capture_output=True,timeout=10)
                report["cleanup_succeeded"]=cleanup.returncode==0
            except Exception as error:
                report["cleanup_succeeded"]=False
                report["cleanup_error_type"]=type(error).__name__
            if not report["cleanup_succeeded"]: report["status"]="failed"
        for connection in sandbox.connections.values(): connection.close()
        report["finished_at"]=datetime.now(timezone.utc).isoformat()
        args.report.write_text(json.dumps(report,indent=2)+"\n")
    print(f'soak: {report["status"]} ({args.report})',flush=True)
    return 0 if report["status"]=="passed" else 1


if __name__=="__main__":
    raise SystemExit(main())
