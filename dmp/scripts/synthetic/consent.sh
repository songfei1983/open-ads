#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
out=$(mktemp -d "${TMPDIR:-/tmp}/consent.XXXXXXXX")
echo "Evidence $out"
CONSENT_PASSWORD=$(openssl rand -hex 24)
export CONSENT_PASSWORD
SSP_PASSWORD=$(openssl rand -hex 24)
SSP_INBOX_BIN="$out/inbox"
export SSP_PASSWORD SSP_INBOX_BIN
unset SSP_SQL
MEDIA_BIN="$out/media"
export MEDIA_BIN
go test -tags measurementlive -race -count=1 -covermode=atomic -coverprofile="$out/media-unit.out" ../../../ssp/internal/ssp/adapter/http
go test -tags measurementlive,medialive -race -cover -covermode=atomic -c -o "$MEDIA_BIN" ../../../ssp/internal/ssp/adapter/http
ssp_pkg=../../../ssp/internal/ssp/dmp
go test -tags consentlive -race -count=1 -covermode=atomic -coverprofile="$out/ssp-unit.out" "$ssp_pkg"
go test -tags consentlive -race -covermode=atomic -cover -c -o "$SSP_INBOX_BIN" "$ssp_pkg"
sql=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=probe -e MARIADB_DATABASE=consent -e MARIADB_PASSWORD="$CONSENT_PASSWORD" mariadb:13.1)
cache=
inbox=
cleanup(){
 if [ -n "$inbox" ];then docker stop "$inbox" >/dev/null;fi
 if [ -n "$cache" ];then docker stop "$cache" >/dev/null;fi
 docker stop "$sql" >/dev/null
}
trap cleanup EXIT
inbox=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=inbox -e MARIADB_DATABASE=inbox -e MARIADB_PASSWORD="$SSP_PASSWORD" mariadb:13.1)
inbox_sql(){
 docker exec -i "$inbox" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -uinbox inbox'
}
cache=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$CONSENT_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ready(){
 n=0
 until docker exec "$inbox" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$sql" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$cache" valkey-cli ping | grep -q PONG; do
   n=$((n+1)); [ "$n" -lt 60 ] || exit 1
   sleep 1
 done
 CONSENT_SQL=$(docker port "$sql" 3306/tcp)
 CONSENT_CACHE=$(docker port "$cache" 6379/tcp)
 SSP_SQL=$(docker port "$inbox" 3306/tcp)
 export SSP_SQL CONSENT_SQL CONSENT_CACHE
}
run(){
 if ! go test -tags consentlive -race -count=1 -v -covermode=atomic -coverprofile="$out/$1.out" -run "$2" ../../internal/dmp/application/consent >"$out/$1.log" 2>&1;then
  tail -25 "$out/$1.log";exit 1
 fi
 if grep -Eq '127[.]0[.]0[.]1|synthetic-sports|subject_ref|[Ss]ignature|[Cc]onsentRevision|[[:xdigit:]]{64}' "$out/$1.log";then
   echo "sensitive data in synthetic logs" >&2; exit 1
 fi
 cat "$out/$1.log"
 if grep -q -- '--- SKIP:' "$out/$1.log";then exit 1;fi
}
ready
docker exec -i "$sql" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe consent' <consent.sql
echo 'CREATE TABLE lookup_receipt(ticket BINARY(64) PRIMARY KEY,matched BOOLEAN NOT NULL CHECK(matched=1)) ENGINE=InnoDB' | inbox_sql
run before '^(TestPurposeSplit|TestMediaLookup|TestLookupSend|TestLookupExit|TestLookupFence|TestHandoffFaults|TestDelivery|TestLostReceipt|TestHandoffOrder|TestHandoffInvalid|TestConsentLive|TestConsentFailures|TestDenyOutage)$'
receipts=$(echo 'SELECT COUNT(*) FROM lookup_receipt' | inbox_sql)
echo "independent SSP receipts $receipts"
test "$receipts" = 4
docker restart "$sql" "$cache" "$inbox" >/dev/null
ready
run after '^(TestLookupRecovery|TestConsentRestart|TestReceiptRestart)$'
receipts=$(echo 'SELECT COUNT(*) FROM lookup_receipt' | inbox_sql)
echo "independent SSP receipts $receipts"
test "$receipts" = 4
for name in TestPurposeSplit TestMediaLookup TestLookupSend TestLookupExit TestLookupFence TestLookupRecovery TestHandoffFaults TestDelivery TestLostReceipt TestReceiptRestart TestHandoffOrder TestHandoffInvalid TestConsentLive TestConsentFailures TestDenyOutage TestConsentRestart;do
 test "$(grep -hFc -- "--- PASS: $name (" "$out"/*.log | awk '{n+=$1} END{print n}')" = 1
done
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "consent live",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out/before.out" "$out/after.out"

for name in TestPurposeSplit TestMediaLookup TestLookupSend TestLookupExit TestLookupFence TestLookupRecovery; do test -s "$out/ssp-$name.out";done
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "SSP inbox",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/ssp-*.out

test -s "$out/media-flow.out"
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "SSP media",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/media-*.out
