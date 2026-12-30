#!/bin/sh
# One disposable supply database, no external endpoints or shared volumes.
set -eu
cd "$(dirname "$0")/../.."
export GOWORK=off
password=$(openssl rand -hex 24)
id=$(docker run -d --rm -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
 -e MARIADB_DATABASE=supply -e MARIADB_USER=probe -e MARIADB_PASSWORD="$password" mariadb:13.1)
trap 'docker stop "$id" >/dev/null' EXIT
n=0
until docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1;do
 n=$((n+1))
 [ "$n" -lt 60 ] || exit 1
 sleep 1
done
for file in migrations/*.up.sql;do
 docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe supply' <"$file"
done
export SSP_MARIADB_TEST_DSN="probe:$password@tcp($(docker port "$id" 3306/tcp))/supply?parseTime=true"
log=$(mktemp "${TMPDIR:-/tmp}/quality.XXXXXXXX")
echo "Evidence $log"
if ! go test -tags qualitylive -race -count=1 -v -run '^TestQualityReplay$' ./internal/ssp/ledger >"$log" 2>&1;then
 tail -20 "$log"
 exit 1
fi
grep '^--- PASS: TestQualityReplay (' "$log"
grep 'event/payable/outbox 1/1/1' "$log"
