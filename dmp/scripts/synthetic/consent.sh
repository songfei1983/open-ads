#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
out=$(mktemp -d "${TMPDIR:-/tmp}/consent.XXXXXXXX")
echo "Evidence $out"
CONSENT_PASSWORD=$(openssl rand -hex 24)
export CONSENT_PASSWORD
sql=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=probe -e MARIADB_DATABASE=consent -e MARIADB_PASSWORD="$CONSENT_PASSWORD" mariadb:13.1)
cache=
cleanup(){
 if [ -n "$cache" ];then docker stop "$cache" >/dev/null;fi
 docker stop "$sql" >/dev/null
}
trap cleanup EXIT
cache=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$CONSENT_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ready(){
 n=0
 until docker exec "$sql" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$cache" valkey-cli ping | grep -q PONG; do
   n=$((n+1)); [ "$n" -lt 60 ] || exit 1
   sleep 1
 done
 CONSENT_SQL=$(docker port "$sql" 3306/tcp)
 CONSENT_CACHE=$(docker port "$cache" 6379/tcp)
 export CONSENT_SQL CONSENT_CACHE
}
run(){
 if ! go test -tags consentlive -race -count=1 -v -covermode=atomic -coverprofile="$out/$1.out" -run "$2" ../../internal/dmp/application/consent >"$out/$1.log" 2>&1;then
  tail -25 "$out/$1.log";exit 1
 fi
 cat "$out/$1.log"
 if grep -q -- '--- SKIP:' "$out/$1.log";then exit 1;fi
}
ready
docker exec -i "$sql" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe consent' <consent.sql
run before '^(TestHandoffFaults|TestDelivery|TestLostReceipt|TestHandoffOrder|TestHandoffInvalid|TestConsentLive|TestConsentFailures|TestDenyOutage)$'
docker restart "$sql" "$cache" >/dev/null
ready
run after '^(TestConsentRestart|TestReceiptRestart)$'
for name in TestHandoffFaults TestDelivery TestLostReceipt TestReceiptRestart TestHandoffOrder TestHandoffInvalid TestConsentLive TestConsentFailures TestDenyOutage TestConsentRestart;do
 test "$(grep -hFc -- "--- PASS: $name (" "$out"/*.log | awk '{n+=$1} END{print n}')" = 1
done
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "consent live",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/*.out
