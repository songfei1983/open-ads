#!/bin/sh
set -eu
cd "$(dirname "$0")"
umask 077
root=$(mktemp -d "${TMPDIR:-/tmp}/projection.XXXXXXXX")
echo "Evidence $root"
run_source() (
out="$root/$1"
mkdir "$out"
case "$1" in
 ssp) db=supply; pkg=../../internal/ssp/ledger; set -- ../../migrations/*.up.sql projection.sql ;;
 dsp) db=demand; pkg=../../../dsp/internal/dsp/conversion; set -- ../../../dsp/migrations/000001_init_dsp_schema.up.sql ../../../dsp/migrations/000008_dsp_conversion.up.sql ../../../dsp/scripts/synthetic/projection.sql ;;
 *) exit 2 ;;
esac

PROJECTION_PASSWORD=$(openssl rand -hex 24)
export PROJECTION_PASSWORD
sql=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE="$db" -e MARIADB_USER=probe -e MARIADB_PASSWORD="$PROJECTION_PASSWORD" mariadb:13.1)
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
 dsn="probe:$PROJECTION_PASSWORD@tcp($(docker port "$sql" 3306/tcp))/$db?parseTime=true"
 export PROJECTION_CH
 if [ "$db" = demand ];then export DSP_MARIADB_TEST_DSN="$dsn";else export SSP_MARIADB_TEST_DSN="$dsn";fi
}
ready
for f in "$@"; do
 docker exec -i "$sql" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe "$MARIADB_DATABASE"' <"$f"
done
query <<'SQL'
CREATE TABLE synthetic_raw (tenant String,source String,event_id String,payload String) ENGINE=MergeTree ORDER BY (tenant,source,event_id);
CREATE VIEW synthetic_events AS SELECT tenant,source,event_id,any(payload) AS payload
 FROM synthetic_raw AS r GROUP BY tenant,source,event_id HAVING uniqExact(r.payload)=1;
SQL
run(){
 if ! go test -tags projectionlive -race -count=1 -covermode=atomic -coverpkg="$pkg",github.com/songfei1983/open-ads/identity/projection -coverprofile="$out/$1.out" -run "$2" -v "$pkg" >"$out/$1.log" 2>&1;then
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
if [ "$db" = demand ];then
 set -- TestProjectionRollback TestProjectionVersions TestProjectionQuarantine TestProjectionRecovery
else
 set -- TestProjectionAckFence TestProjectionQuarantine TestProjectionCommit TestProjectionRecovery
fi
for name in "$@";do
 grep -q -- "--- PASS: $name (" "$out/before.log"
done
grep -q -- "--- PASS: TestProjectionRecovery (" "$out/after.log"
)
gate(){
 pat=$1
 shift
 awk -v pat="$pat" 'NF==3 && index($1,pat) {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print pat,hit "/" n;if (!n||100*hit<85*n) exit 1}' "$@"
}
# Keep both databases disposable and distinct. Only the common projector
# combines profiles across the two consumers, each source gates on its own.
run_source ssp
run_source dsp
gate '/ssp/internal/ssp/ledger/' "$root"/ssp/*.out
gate '/dsp/internal/dsp/conversion/' "$root"/dsp/*.out
gate '/identity/projection/' "$root"/ssp/*.out "$root"/dsp/*.out
