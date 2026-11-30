#!/usr/bin/env python3
"""Collect only timestamp/status/whole-ms duration from DSP billable logs, or summarize a load window."""
import argparse
from collections import Counter
from datetime import datetime
import gzip
import json
from pathlib import Path
import sys


def billable_measurement(line):
    record=json.loads(line)
    if record.get("msg")!="http request" or not record.get("path",record.get("route","")).startswith("/rtb/v1/billable/"):
        return None
    return [record["time"],int(record["duration_ms"]),int(record["status"])]


def quantiles(histogram):
    count=sum(histogram.values())
    def percentile(p):
        threshold=(p*count+99)//100; seen=0
        for value,amount in sorted(histogram.items()):
            seen+=amount
            if seen>=threshold:return value
        return None
    return {"count":count,"p95_floor_ms":percentile(95),"p99_floor_ms":percentile(99),"max_floor_ms":max(histogram,default=None)}


def summarize(journal,report):
    start=datetime.fromisoformat(report["load"]["window_started_at"])
    end=datetime.fromisoformat(report["finished_at"])
    window_end=datetime.fromisoformat(report["load"]["window_ended_at"])
    hist=Counter();statuses=Counter();minutes={};after=0
    with gzip.open(journal,"rt") as stream:
        for line in stream:
            stamp,duration,status=json.loads(line)
            at=datetime.fromisoformat(stamp)
            if not start<=at<=end:continue
            index=int((at-start).total_seconds()//60)
            minutes.setdefault(index,Counter())[duration]+=1
            hist[duration]+=1;statuses[status]+=1
            after+=int(at>=window_end)
    return {"measurement":"server handler duration truncated to whole milliseconds; not exact client/network latency",
            **quantiles(hist),"status_counts":dict(statuses),"completed_after_load_window":after,
            "minutes":[{"minute":index,**quantiles(values)} for index,values in sorted(minutes.items())]}


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode",choices=("collect","summarize"))
    parser.add_argument("--journal",type=Path,required=True)
    parser.add_argument("--report",type=Path)
    parser.add_argument("--output",type=Path)
    args=parser.parse_args()
    if args.mode=="collect":
        with gzip.open(args.journal,"xt",compresslevel=1) as output:
            for line in sys.stdin:
                try:record=billable_measurement(line)
                except (ValueError,KeyError,TypeError):continue
                if record is not None:output.write(json.dumps(record)+"\n")
    else:
        if not args.report or not args.output:parser.error("summarize requires report and output")
        result=summarize(args.journal,json.loads(args.report.read_text()))
        args.output.write_text(json.dumps(result,indent=2)+"\n")


if __name__=="__main__":main()
