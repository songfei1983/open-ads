#!/bin/sh
# Resolve the existing workspace-local DMP adapter without writing go.work.sum.
set -eu
cd "$(dirname "$0")"
export GOWORK=off GOPROXY=off
tmp=$(mktemp -d)
. ./local-dmp.inc
export GOFLAGS="-mod=readonly -modfile=$tmp/paired.mod"
echo "Evidence $tmp"
run(){
 if ! sh worker.sh "--$1" >"$tmp/$1.log" 2>&1;then tail -16 "$tmp/$1.log";exit 1;fi
 if grep -q -- '--- SKIP:' "$tmp/$1.log";then exit 1;fi
 grep "^--- PASS: $2 (" "$tmp/$1.log"
}
run paired TestPairedAdmission
grep 'isolated writer killed at post-insert barrier' "$tmp/paired.log"
grep 'lost ack: sending through expiry' "$tmp/paired.log"
grep 'PASS closed event fields and restricted aggregate' "$tmp/paired.log"
grep 'PASS paired ClickHouse counts and amounts' "$tmp/paired.log"
grep '^--- PASS: TestPairedErase (' "$tmp/paired.log"
grep 'PASS isolated paired aggregate' "$tmp/paired.log"
run admission TestReportAdmission
paired_out=$(awk '/^Synthetic objects /{print $3}' "$tmp/paired.log")
base_out=$(awk '/^Synthetic objects /{print $3}' "$tmp/admission.log")
gate(){
 pkg=$1
 shift
 awk -v pkg="$pkg" 'NF==3 && index($1,pkg){size[$1]=$2;if($3>0)hit[$1]=$2}
 END{for(i in size){n+=size[i];h+=hit[i]}print pkg,h "/" n;if(!n||100*h<85*n)exit 1}' "$@"
}
gate '/identity/watermark/cohort/' "$paired_out/paired.out"
gate '/dmp/synthetic/' "$paired_out/paired.out" "$base_out/grant.out"
