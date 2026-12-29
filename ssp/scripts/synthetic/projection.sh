#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
out=$(mktemp -d "${TMPDIR:-/tmp}/projection.XXXXXXXX")
echo "Evidence $out"
PROJECTION_PASSWORD=$(openssl rand -hex 24)
export PROJECTION_PASSWORD
sql=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=supply -e MARIADB_USER=probe -e MARIADB_PASSWORD="$PROJECTION_PASSWORD" mariadb:13.1)
ch=
cleanup(){
 if [ -n "$ch" ];then docker stop "$ch" >/dev/null;fi
 docker stop "$sql" >/dev/null
}
trap cleanup EXIT
ch=$(docker run --rm -d -p 127.0.0.1::8123 -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$PROJECTION_PASSWORD" clickhouse/clickhouse-server:26.9-alpine)
query(){
 docker exec -i "$ch" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery'
}
ready(){
 n=0
 until docker exec "$sql" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && echo "SELECT 1" | query >/dev/null 2>&1;do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
 done
 PROJECTION_CH=$(docker port "$ch" 8123/tcp)
 SSP_MARIADB_TEST_DSN="probe:$PROJECTION_PASSWORD@tcp($(docker port "$sql" 3306/tcp))/supply?parseTime=true"
 export PROJECTION_CH SSP_MARIADB_TEST_DSN
}
ready
for f in ../../migrations/*.up.sql projection.sql; do
 docker exec -i "$sql" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe supply' <"$f"
done
query <<'SQL'
CREATE TABLE synthetic_raw (tenant String,source String,event_id String,payload String) ENGINE=MergeTree ORDER BY (tenant,source,event_id);
CREATE VIEW synthetic_events AS SELECT tenant,source,event_id,any(payload) AS payload
 FROM synthetic_raw AS r GROUP BY tenant,source,event_id HAVING uniqExact(r.payload)=1;
SQL
run(){
 if ! go test -tags projectionlive -race -count=1 -covermode=atomic -coverprofile="$out/$1.out" -run "$2" -v ../../internal/ssp/ledger >"$out/$1.log" 2>&1;then
 tail -22 "$out/$1.log";exit 1
 fi
 grep -E 'PASS: TestProjection|coverage:' "$out/$1.log"
 if grep -q -- '--- SKIP:' "$out/$1.log";then exit 1;fi
}
unset PROJECTION_RESTART
run before 'Test'
docker restart "$sql" "$ch" >/dev/null
ready
export PROJECTION_RESTART=yes
run after '^TestProjectionRecovery$'
for name in TestProjectionAckFence TestProjectionRecovery TestProjectionCommit TestProjectionQuarantine;do
 grep -q -- "--- PASS: $name (" "$out/before.log"
done
grep -q -- "--- PASS: TestProjectionRecovery (" "$out/after.log"
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "ledger live",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/before.out "$out"/after.out
