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
for file in migrations/*.up.sql scripts/synthetic/web.sql;do
 docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe supply' <"$file"
done
export SSP_MARIADB_TEST_DSN="probe:$password@tcp($(docker port "$id" 3306/tcp))/supply?parseTime=true"
log=$(mktemp "${TMPDIR:-/tmp}/quality.XXXXXXXX")
echo "Evidence $log"
go test -race -count=1 -tags qualitylive -covermode=atomic -coverprofile="$log.unit" ./internal/ssp/quality
if ! go test -covermode=atomic -coverpkg=github.com/songfei1983/open-ads/ssp/internal/ssp/quality -coverprofile="$log.out" -tags qualitylive -race -count=1 -v -run '^Test(QualityReplay|WebObservation)$' ./internal/ssp/ledger >"$log" 2>&1;then
 tail -20 "$log"
 exit 1
fi
grep '^--- PASS: TestQualityReplay (' "$log"
grep 'event/payable/outbox 1/1/1' "$log"
grep '^--- PASS: TestWebObservation (' "$log"
grep 'event/payable/outbox/sample 10/10/10/10 amount=25000' "$log"

if grep -Eq -- '--- (FAIL|SKIP):|cleanup .*Error' "$log";then exit 1;fi
awk 'NF==3&&index($1,"/quality/web_live.go:"){n+=$2;if($3>0)h+=$2}END{print "web_live",h "/" n;if(!n||100*h<85*n)exit 1}' "$log.out"

awk 'NF==3 && index($1,"/ssp/internal/ssp/quality/"){
 if (($1 in size) && size[$1]!=$2)exit 1
 size[$1]=$2;if($3>0)hit[$1]=$2
}END{for(i in size){n+=size[i];h+=hit[i]}print "quality combined",h "/" n;if(!n||100*h<85*n)exit 1}' "$log.unit" "$log.out"
