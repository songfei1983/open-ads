#!/usr/bin/env python3
"""Private CPU counters for a disposable native runner; no command arguments."""
import argparse
import datetime
import json
import os
from pathlib import Path
import signal
import threading


def process_counters(pid, raw):
    left,right=raw.index('('),raw.rindex(')')
    fields=raw[right+2:].split()
    return {'pid':pid,'name':raw[left+1:right], 'parent_pid':int(fields[1]),
            'start_ticks':int(fields[19]),'user_ticks':int(fields[11]),'system_ticks':int(fields[12])}


def sample(proc=Path('/proc')):
    processes=[]
    for path in proc.iterdir():
        if not path.name.isdigit():continue
        try:processes.append(process_counters(int(path.name),(path/'stat').read_text()))
        except (OSError,ValueError,IndexError):continue
    return {'at':datetime.datetime.now(datetime.timezone.utc).isoformat(),'clock_ticks_per_second':os.sysconf('SC_CLK_TCK'),
            'host_cpu_ticks':list(map(int,(proc/'stat').read_text().splitlines()[0].split()[1:9])), 'processes':processes}


def main():
    parser=argparse.ArgumentParser(description=__doc__);parser.add_argument('--output',type=Path,required=True)
    args=parser.parse_args();os.umask(0o077)
    stopped=threading.Event()
    for event in (signal.SIGINT,signal.SIGTERM):signal.signal(event,lambda *_:stopped.set())
    with args.output.open('x') as output:
        while not stopped.is_set():
            output.write(json.dumps(sample())+'\n');output.flush();stopped.wait(1)


if __name__=='__main__':main()
