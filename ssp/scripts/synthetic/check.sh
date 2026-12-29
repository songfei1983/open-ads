#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$supply" "$file"; done
apply_sql "$supply" 000001_publish.up.sql
apply_sql "$supply" 000001_publish.down.sql
apply_sql "$supply" 000001_publish.up.sql
vk=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$RBAC_LIVE_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ids="$ids $vk"
ready(){
 n=0
 until docker exec "$vk" valkey-cli ping 2>/dev/null | grep -q PONG; do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
 done
 SUPPLY_VALKEY_ADDR=$(docker port "$vk" 6379/tcp)
 export SUPPLY_VALKEY_ADDR
}
ready
go test -tags inventorylive -race -count=1 -v -run '^(TestInventoryLive|TestPublisherSupplyLive)$' ../../internal/ssp/control
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in "$iam" "$supply" "$demand"; do wait_db "$cid"; done
ports
go test -tags inventorylive -race -count=1 -v -run '^TestInventoryRestart$' ../../internal/ssp/control
if reason=$(apply_sql "$supply" 000001_publish.down.sql 2>&1); then exit 1; fi
printf '%s\n' "$reason" | grep '1644.*retain inventory audit'
