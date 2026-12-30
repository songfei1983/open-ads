# Sourced only after the isolated finance journey. Use its cleanup trap.
export PROJECTION_PASSWORD="$RBAC_LIVE_PASSWORD"
ch=$(docker run --rm -d -p 127.0.0.1::8123 -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$PROJECTION_PASSWORD" clickhouse/clickhouse-server:26.9-alpine)
ids="$ids $ch"
analytics(){
 docker exec -i "$ch" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery'
}
joint(){
 n=0
 until echo 'SELECT 1' | analytics >/dev/null 2>&1; do
  n=$((n+1)); [ "$n" -lt 60 ] || exit 1
  sleep 1
 done
 if [ "$1" = before ]; then analytics < ../../../ssp/scripts/synthetic/analytics.sql; fi
 PROJECTION_CH=$(docker port "$ch" 8123/tcp)
 export PROJECTION_CH
 export PROJECTION_PHASE="$1"
 log="$PRIVATE_ASSETS/$1.log"
 if ! go test -race -count=1 -covermode=atomic -coverpkg=github.com/songfei1983/open-ads/identity/watermark,github.com/songfei1983/open-ads/dsp/internal/dsp/conversion -coverprofile="$PRIVATE_ASSETS/$1.out" -tags projectionlive,financeprojection -v -run '^TestJointProjection$' ../../internal/dsp/conversion >"$log" 2>&1; then tail -20 "$log";exit 1;fi
 grep -o 'ledger_snapshot=[0-9a-f]*' "$log" > "$log.snap"
 test "$(wc -l < "$log.snap")" -eq 2
 grep '^--- PASS: TestJointProjection (' "$log"
}
joint before
docker restart "$supply" "$demand" "$ch" >/dev/null
wait_db "$supply"
wait_db "$demand"
ports
joint after
docker restart "$demand" >/dev/null
wait_db "$demand"
ports
joint sealed
cmp "$PRIVATE_ASSETS/before.log.snap" "$PRIVATE_ASSETS/sealed.log.snap"
test "$(grep -c 'persistent DSP seal verified' "$PRIVATE_ASSETS/sealed.log")" -eq 2
cmp "$PRIVATE_ASSETS/before.log.snap" "$PRIVATE_ASSETS/after.log.snap"
test "$(grep -c 'SIGKILL confirmed' "$PRIVATE_ASSETS/before.log")" -eq 2
test "$(grep -c 'ack=2 physical=3 logical=3 refund=1' "$PRIVATE_ASSETS/after.log")" -eq 2
grep 'late cumulative refund=' "$PRIVATE_ASSETS/after.log"
test "$(grep -c 'unconfirmed restart blocked then ssp=1 dsp=2 confirmed' "$PRIVATE_ASSETS/after.log")" -eq 2
grep 'continuous cut ssp=1 dsp=3 hole blocked rollback verified' "$PRIVATE_ASSETS/after.log"
(cd ../../../identity && go test -race -count=1 -covermode=atomic -coverprofile="$PRIVATE_ASSETS/window.out" -tags projectionlive,financeprojection ./watermark)
go test -race -count=1 -covermode=atomic -coverprofile="$PRIVATE_ASSETS/boundary.out" -tags projectionlive,financeprojection \
 -run '^Test(RejectBeforeStorage|RecordBoundary|RecordDecision|WriteFailureRollsBack)$' -v ../../internal/dsp/conversion >"$PRIVATE_ASSETS/boundary.log"
test "$(grep -c '^--- PASS: Test' "$PRIVATE_ASSETS/boundary.log")" -eq 4
gate_measurement(){
 pattern=$1
 shift
 awk -v path="$pattern" 'NF==3 && index($1,path){size[$1]=$2;if($3>0)hit[$1]=$2}
 END{for(i in size){n+=size[i];h+=hit[i]}print path,h "/" n;if(!n||100*h<85*n)exit 1}' "$@"
}
set -- "$PRIVATE_ASSETS/before.out" "$PRIVATE_ASSETS/after.out" "$PRIVATE_ASSETS/sealed.out"
gate_measurement '/identity/watermark/' "$@" "$PRIVATE_ASSETS/window.out"
gate_measurement '/dsp/internal/dsp/conversion/seal.go:' "$@"
gate_measurement '/dsp/internal/dsp/conversion/' "$@" "$PRIVATE_ASSETS/boundary.out"
