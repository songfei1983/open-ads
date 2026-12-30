#!/bin/sh
# Independent, disposable suites. Only the same DMP source package combines profiles.
set -eu
export GOWORK=off
cd "$(dirname "$0")"
umask 077
out=$(mktemp -d "${TMPDIR:-/tmp}/attribution.XXXXXXXX")
echo "Evidence $out"
tmp=$out
. ./local-dmp.inc
run(){
 log=$1
 shift
 flags=-mod=readonly
 if [ "$1" = worker.sh ]; then flags="$flags -modfile=$tmp/paired.mod";fi
 if ! GOFLAGS="$flags" sh "$@" >"$log" 2>&1;then tail -15 "$log";exit 1;fi
 if grep -q -- '--- SKIP:' "$log";then exit 1;fi
}
run "$out/orders.log" worker.sh --attribution
grep '^--- PASS: TestReportGrant (' "$out/orders.log"
grep '^PASS delta_us=0 revenue=5000 ROAS=2.5$' "$out/orders.log"
grep '^PASS zero denominators unknown$' "$out/orders.log"
grep 'signed v1=' "$out/orders.log"
orders=$(awk '/^Synthetic objects /{sub(/^Synthetic objects /,"");print}' "$out/orders.log")
run "$out/withdraw.log" worker.sh --withdraw
grep '^--- PASS: TestReportGrant (' "$out/withdraw.log"
grep 'withdrawal epoch=2 delivered=2 spend=2000 payable=2000' "$out/withdraw.log"
grep 'pending=2 drained=false' "$out/withdraw.log"
grep '^PASS restricted read/export denied' "$out/withdraw.log"
withdraw=$(awk '/^Synthetic objects /{sub(/^Synthetic objects /,"");print}' "$out/withdraw.log")
run "$out/unknown.log" worker.sh --withdraw-unknown
grep '^--- PASS: TestEraseDelivery (' "$out/unknown.log"
grep 'absent witness remains pending' "$out/unknown.log"
for log in "$out/withdraw.log" "$out/unknown.log";do grep 'two consumers, one dispatch and one lookup' "$log";done
unknown=$(awk '/^Synthetic objects /{sub(/^Synthetic objects /,"");print}' "$out/unknown.log")
grep 'unlink A=2 B=0 orders retained=4 receipt recovered' "$out/withdraw.log"
grep 'unlink rollback links=4 receipts=0 pending' "$out/unknown.log"
run "$out/tasks.log" ../../../dmp/scripts/synthetic/withdrawal-live.sh
grep '^--- PASS: TestEraseDelivery (' "$out/withdraw.log"
grep '^--- PASS: TestExportPreflight (' "$out/tasks.log"
grep '^--- PASS: TestExportExpiry (' "$out/tasks.log"
for name in Claim Blocked Stale Queue;do grep -q "^--- PASS: TestErase$name (" "$out/tasks.log";done
for name in Atomic LostReply Binding Concurrent;do grep -q "^--- PASS: TestWithdrawal$name (" "$out/tasks.log";done
tasks=$(awk '/^Evidence /{sub(/^Evidence /,"");print}' "$out/tasks.log")
run "$out/consent.log" ../../../dmp/scripts/synthetic/consent.sh
consent=$(awk '/^Evidence /{sub(/^Evidence /,"");print}' "$out/consent.log")
gate(){
 pkg=$1
 shift
 awk -v pkg="$pkg" 'NF==3 && index($1,pkg){sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print pkg,hit "/" n;if(!n||100*hit<85*n)exit 1}' "$@"
}
go -C ../../../dmp test -tags consentlive,reportlive -race -count=1 -covermode=atomic -coverprofile="$out/checkpoint.out" -run '^TestCheckpoint' -v ./internal/dmp/application/consent >"$out/checkpoint.log"
for name in TestCheckpointReplay TestCheckpointIsolation TestCheckpointInvalid TestCheckpointScopeDigest;do
 grep -q "^--- PASS: $name (" "$out/checkpoint.log"
done
gate '/dmp/synthetic/' "$orders/grant.out" "$withdraw/grant.out"
gate '/dmp/internal/dmp/application/consent/' "$orders/grant.out" "$withdraw/grant.out" "$consent/before.out" "$consent/after.out" "$out/checkpoint.out" "$tasks/tasks.out" "$withdraw/erase.out" "$unknown/erase.out"
gate '/dsp/internal/dsp/unlink/' "$withdraw/grant.out" "$unknown/grant.out"
