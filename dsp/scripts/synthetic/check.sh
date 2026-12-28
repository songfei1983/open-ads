#!/bin/sh
# Dedicated primaries with independent ephemeral volumes and loopback ports.
set -eu
cd "$(dirname "$0")"
RBAC_LIVE_PASSWORD=$(openssl rand -hex 24)
export RBAC_LIVE_PASSWORD
ids=""
cleanup(){
  for cid in $ids; do docker stop "$cid" >/dev/null || true; done
}
trap cleanup EXIT
start_db(){
  id=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
    -e MARIADB_DATABASE="$1" -e MARIADB_USER=probe -e MARIADB_PASSWORD="$RBAC_LIVE_PASSWORD" mariadb:13.1)
  ids="$ids $id"
}
wait_db(){
  n=0
  until docker exec "$1" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; do
    n=$((n+1))
    [ "$n" -lt 60 ] || exit 1
    sleep 1
  done
}
apply_sql(){
  docker exec -i "$1" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe "$MARIADB_DATABASE"' <"$2"
}
start_db iam
iam=$id
start_db ssp_db
supply=$id
start_db dsp_db
demand=$id
for cid in $ids; do wait_db "$cid"; done
for file in ../../../identity/migrations/00000[123]_*.up.sql; do apply_sql "$iam" "$file"; done
for cid in "$supply" "$demand"; do
  apply_sql "$cid" ../../../identity/rbac/target/000001_fence.up.sql
  apply_sql "$cid" ../../../identity/rbac/target/000001_fence.down.sql
  apply_sql "$cid" ../../../identity/rbac/target/000001_fence.up.sql
done
ports(){
  RBAC_LIVE_ADDR=$(docker port "$iam" 3306/tcp)
  RBAC_SUPPLY_ADDR=$(docker port "$supply" 3306/tcp)
  RBAC_DEMAND_ADDR=$(docker port "$demand" 3306/tcp)
  export RBAC_LIVE_ADDR RBAC_SUPPLY_ADDR RBAC_DEMAND_ADDR
}
ports
for file in ../../migrations/*.up.sql; do apply_sql "$demand" "$file"; done
apply_sql "$demand" ../../../deployments/mariadb-init/03-seed-sandbox-tenant.sql
apply_sql "$demand" 000001_campaign.up.sql
apply_sql "$demand" 000001_campaign.down.sql
apply_sql "$demand" 000001_campaign.up.sql
go test -tags draftlive -race -count=1 -v -run '^TestDraftLive$' ../../internal/dsp/control
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in $ids; do wait_db "$cid"; done
ports
go test -tags draftlive -race -count=1 -v -run '^TestDraftRestart$' ../../internal/dsp/control
if reason=$(apply_sql "$demand" 000001_campaign.down.sql 2>&1); then
  echo 'unexpected removal of audit receipts' >&2
  exit 1
fi
printf '%s\n' "$reason" | grep '1644.*retain synthetic campaign audit'
