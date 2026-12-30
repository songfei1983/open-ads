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
    -e MARIADB_DATABASE=iam -e MARIADB_USER=probe -e MARIADB_PASSWORD="$RBAC_LIVE_PASSWORD" mariadb:13.1)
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
  docker exec -i "$1" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe iam' <"$2"
}
start_db
iam=$id
start_db
supply=$id
start_db
demand=$id
for cid in $ids; do wait_db "$cid"; done
for file in ../migrations/00000[123]_*.up.sql; do apply_sql "$iam" "$file"; done
for cid in "$supply" "$demand"; do
  apply_sql "$cid" target/000001_fence.up.sql
  apply_sql "$cid" target/000001_fence.down.sql
  apply_sql "$cid" target/000001_fence.up.sql
done
ports(){
  RBAC_LIVE_ADDR=$(docker port "$iam" 3306/tcp)
  RBAC_SUPPLY_ADDR=$(docker port "$supply" 3306/tcp)
  RBAC_DEMAND_ADDR=$(docker port "$demand" 3306/tcp)
  export RBAC_LIVE_ADDR RBAC_SUPPLY_ADDR RBAC_DEMAND_ADDR
}
ports
if [ "${1:-}" = ticket ]; then
  apply_sql "$iam" ticket.sql
  go test -tags 'qualitylive rbaclive fencecheck' -race -count=1 -covermode=atomic -coverprofile="${2:?coverage path required}" -v -run '^TestTicketIAM$' .
  exit 0
fi
go test -tags 'rbaclive fencecheck' -race -count=1 -v -run '^TestFenceBeforeRestart$' .
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in $ids; do wait_db "$cid"; done
ports
go test -tags 'rbaclive fencecheck' -race -count=1 -v -run '^TestFenceAfterRestart$' .
go test -tags 'rbaclive fencecheck' -race -count=1 -v -run '^TestFenceHTTP$' .
go test -tags 'rbaclive fencecheck' -race -count=1 -v -run '^TestFenceRemove$' .
