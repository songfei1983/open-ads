#!/bin/sh
# Dedicated primaries with independent ephemeral volumes and loopback ports.
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$demand" "$file"; done
vk=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$RBAC_LIVE_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ids="$ids $vk"
ready(){
 n=0
 until docker exec "$vk" valkey-cli ping 2>/dev/null | grep -q PONG; do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
 done
 PAUSED_ADDR=$(docker port "$vk" 6379/tcp)
 export PAUSED_ADDR
}
ready
echo 'CREATE TABLE isolated_bid_probe (id INT PRIMARY KEY);' | docker exec -i "$demand" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe "$MARIADB_DATABASE"'
export DSP_MARIADB_TEST_DSN="probe:$RBAC_LIVE_PASSWORD@tcp($RBAC_DEMAND_ADDR)/dsp_db?parseTime=true&loc=UTC"
go test -race -count=1 -tags budgetprobe -v -run '^(TestTenantBidHolds|TestTenantHTTPBid|TestSSPTenantLoss)$' ../../internal/dsp/lease
