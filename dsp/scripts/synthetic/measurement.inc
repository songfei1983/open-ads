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
 if ! go test -race -count=1 -tags projectionlive,financeprojection -v -run '^TestJointProjection$' ../../internal/dsp/conversion >"$log" 2>&1; then tail -20 "$log";exit 1;fi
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
cmp "$PRIVATE_ASSETS/before.log.snap" "$PRIVATE_ASSETS/after.log.snap"
test "$(grep -c 'SIGKILL confirmed' "$PRIVATE_ASSETS/before.log")" -eq 2
test "$(grep -c 'ack=2 physical=3 logical=3 refund=1' "$PRIVATE_ASSETS/after.log")" -eq 2
grep 'late cumulative refund=' "$PRIVATE_ASSETS/after.log"
