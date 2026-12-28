#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
ch=$(docker run --rm -d -p 127.0.0.1::9000 -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$RBAC_LIVE_PASSWORD" -e CLICKHOUSE_DB=dmp clickhouse/clickhouse-server:26.9-alpine)
ids="$ids $ch"
query(){
 docker exec -i "$ch" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --database dmp --multiquery'
}
ready(){
 n=0
 until echo 'SELECT 1' | query >/dev/null 2>&1; do
 n=$((n+1))
 [ "$n" -lt 60 ] || exit 1
 sleep 1
 done
 SEGMENT_ADDR=$(docker port "$ch" 9000/tcp)
 export SEGMENT_ADDR
}
ready
for file in ../../migrations/*.up.sql; do query <"$file"; done
probe(){
 go test -tags segmentlive -race -count=1 -v -run "^TestSegment$1$" ../../internal/dmp/control
}
probe Live
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in "$iam" "$supply" "$demand"; do wait_db "$cid"; done
ports
ready
probe Restart
