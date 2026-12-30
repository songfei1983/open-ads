#!/bin/sh
set -eu
cd "$(dirname "$0")"
export CONSENT_PASSWORD="$(openssl rand -hex 24)"
sql=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=probe -e MARIADB_DATABASE=consent -e MARIADB_PASSWORD="$CONSENT_PASSWORD" mariadb:13.1)
cache=
trap 'docker stop "$sql" ${cache:+"$cache"} >/dev/null' EXIT
cache=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$CONSENT_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
n=0
until docker exec "$sql" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$cache" valkey-cli ping | grep -q PONG;do
 n=$((n+1));test "$n" -lt 60 || exit 1
 sleep 1
done
docker exec -i "$sql" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe consent' <consent.sql
CONSENT_SQL=$(docker port "$sql" 3306/tcp)
CONSENT_CACHE=$(docker port "$cache" 6379/tcp)
export CONSENT_SQL CONSENT_CACHE
out=$(mktemp -d "${TMPDIR:-/tmp}/withdrawal.XXXXXXXX")
echo "Evidence $out"
go test -race -tags consentlive,reportlive -count=1 -covermode=atomic -coverprofile="$out/tasks.out" -v -run '^Test(Paired(Target|Mapping|Rollback|Isolation)|Checkpoint.*|Stored.*|Export(Preflight|Expiry)|Withdrawal(Atomic|LostReply|Binding|Concurrent)|Erase(Claim|Blocked|Stale|Queue))$' ../../internal/dmp/application/consent

docker restart "$sql" >/dev/null
n=0
until docker exec "$sql" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1;do
 n=$((n+1));test "$n" -lt 60 || exit 1
 sleep 1
done
CONSENT_SQL=$(docker port "$sql" 3306/tcp)
go test -race -tags consentlive,reportlive -count=1 -covermode=atomic -coverprofile="$out/restart.out" -v -run '^TestPairedRestart$' ../../internal/dmp/application/consent
