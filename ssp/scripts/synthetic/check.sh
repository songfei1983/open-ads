#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$supply" "$file"; done
apply_sql "$supply" 000001_publish.up.sql
apply_sql "$supply" 000001_publish.down.sql
apply_sql "$supply" 000001_publish.up.sql
go test -tags inventorylive -race -count=1 -v -run '^TestInventoryLive$' ../../internal/ssp/control
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in $ids; do wait_db "$cid"; done
ports
go test -tags inventorylive -race -count=1 -v -run '^TestInventoryRestart$' ../../internal/ssp/control
if reason=$(apply_sql "$supply" 000001_publish.down.sql 2>&1); then exit 1; fi
printf '%s\n' "$reason" | grep '1644.*retain inventory audit'
