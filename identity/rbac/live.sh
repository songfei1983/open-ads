#!/bin/sh
# One disposable database. No host data or persistent user volumes.
set -eu
cd "$(dirname "$0")"
RBAC_LIVE_PASSWORD=$(openssl rand -hex 24)
export RBAC_LIVE_PASSWORD
id=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
  -e MARIADB_DATABASE=iam -e MARIADB_USER=probe -e MARIADB_PASSWORD="$RBAC_LIVE_PASSWORD" mariadb:13.1)
trap 'docker stop "$id" >/dev/null' EXIT
n=0
until docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; do
  n=$((n+1))
  [ "$n" -lt 60 ] || exit 1
  sleep 1
done
RBAC_LIVE_ADDR=$(docker port "$id" 3306/tcp)
export RBAC_LIVE_ADDR
docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe iam' <../migrations/000001_rbac.up.sql
docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe iam' <../migrations/000002_revocation.up.sql
go test -race -tags rbaclive -count=1 -v -cover .
