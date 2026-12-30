#!/bin/sh
# Dedicated primaries with independent ephemeral volumes and loopback ports.
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
brand=no
if [ "${1:-}" = --brand-win ];then brand=yes;set -- --win;fi
export LOSE_WITNESS=no
if [ "${1:-}" = --withdraw-unknown ];then
 export LOSE_WITNESS=yes
 set -- --withdraw
fi
export REPORT_WITHDRAW=no
if [ "${1:-}" = --withdraw ]; then
 export REPORT_WITHDRAW=yes
 set -- --attribution
fi
paired=no
if [ "${1:-}" = --paired ];then
 paired=yes
 set -- --admission
fi
admission=no
if [ "${1:-}" = --admission ];then
 admission=yes
 set -- --attribution
fi
grant=no
if [ "${1:-}" = --attribution ]; then
 grant=yes
 set -- --win
fi
report=no
if [ "${1:-}" = --report ]; then
 report=yes
 set -- --win
fi
measurement=no
if [ "${1:-}" = --measurement ]; then
 measurement=yes
 set -- --finance
fi
for file in ../../../ssp/migrations/*.up.sql; do apply_sql "$supply" "$file"; done
if [ "${1:-}" = "--win" ] || [ "${1:-}" = "--finance" ]; then apply_sql "$supply" ../../../ssp/scripts/synthetic/000001_publish.up.sql; fi
for file in ../../migrations/*.up.sql; do apply_sql "$demand" "$file"; done
apply_sql "$demand" ../../../deployments/mariadb-init/03-seed-sandbox-tenant.sql
apply_sql "$demand" 000001_campaign.up.sql
for file in ../../../identity/migrations/00000[456]_*.up.sql; do apply_sql "$iam" "$file"; done
apply_sql "$demand" 000002_upload.up.sql
apply_sql "$demand" 000002_upload.down.sql
apply_sql "$demand" 000002_upload.up.sql
apply_sql "$demand" 000003_publication.up.sql
apply_sql "$demand" 000003_publication.down.sql
apply_sql "$demand" 000003_publication.up.sql
apply_sql "$demand" 000004_delivery.up.sql
apply_sql "$demand" 000004_delivery.down.sql
apply_sql "$demand" 000004_delivery.up.sql
PRIVATE_ASSETS=$(mktemp -d "${TMPDIR:-/tmp}/spec02-publish.XXXXXXXX")
export PRIVATE_ASSETS
echo "Synthetic objects $PRIVATE_ASSETS"
vk=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$RBAC_LIVE_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ids="$ids $vk"
ready(){
 n=0
 until docker exec "$vk" valkey-cli ping 2>/dev/null | grep -q PONG; do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
 done
 PAUSED_ADDR=$(docker port "$vk" 6379/tcp)
 export PAUSED_ADDR
}
ready
go test -tags draftlive,inventorylive -race -count=1 -v -run '^TestPausedWorkerLive$' ../../internal/dsp/control
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in "$iam" "$supply" "$demand"; do wait_db "$cid"; done
ports
ready
vk=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$RBAC_LIVE_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ids="$ids $vk"
original_addr=$PAUSED_ADDR
ready
export DELIVERY_ADDR="$PAUSED_ADDR"
export PAUSED_ADDR="$original_addr"
case_name=TestPausedWorkerRestart
if [ "${1:-}" = "--win" ]; then case_name=TestPublisherWin; fi
if [ "${1:-}" = "--finance" ]; then case_name=TestFrozenFinance; fi
if [ "$measurement" = yes ] || [ "$admission" = yes ]; then
 apply_sql "$supply" ../../../ssp/scripts/synthetic/projection.sql
 apply_sql "$demand" projection.sql
fi
if [ "$report" = yes ];then case_name=TestReportSource;fi
tags=draftlive,inventorylive
set --
if [ "$grant" = yes ];then
 if [ "$REPORT_WITHDRAW" = yes ];then apply_sql "$demand" unlink.sql;fi
 start_db consent
 wait_db "$id"
 apply_sql "$id" ../../../dmp/scripts/synthetic/consent.sql
 report_db_id=$id
 REPORT_DB=$(docker port "$id" 3306/tcp)
 export REPORT_DB
 if [ "$admission" = no ];then
 . ./report-ch.inc
 export REPORT_CH="$ch"
 echo 'CREATE TABLE metrics(version UInt16,synthetic UInt8,currency String,imps Int64,clicks Int64,cost Int64,net Int64,lag_us Int64) ENGINE=MergeTree ORDER BY tuple()' | shadow
 fi
 case_name=TestReportGrant
 tags=$tags,consentlive,reportlive
 set -- -covermode=atomic -coverprofile="$PRIVATE_ASSETS/grant.out" -coverpkg=github.com/songfei1983/open-ads/dsp/internal/dsp/unlink,github.com/songfei1983/open-ads/dmp/synthetic,github.com/songfei1983/open-ads/dmp/internal/dmp/application/consent
fi
if [ "$admission" = yes ];then
 case_name=TestReportAdmission
 tags=$tags,projectionlive,financeprojection
 . ./admission.inc
 if [ "$paired" = yes ];then
  case_name=TestPairedAdmission
  ch=$(docker run --rm -d --network none --label openads.withdrawal=isolated-paired-v1 -v "$PWD/restricted.xml:/etc/clickhouse-server/users.d/restricted.xml:ro" -e RESTRICTED_PASSWORD="$(openssl rand -hex 24)" -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$RBAC_LIVE_PASSWORD" clickhouse/clickhouse-server:26.9-alpine)
  ids="$ids $ch"
  export PAIRED_RECEIVER="$ch"
  paired_sql(){
   docker exec -i "$ch" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery'
  }
  n=0
  until echo 'SELECT 1' | paired_sql >/dev/null 2>&1;do
   n=$((n+1));test "$n" -lt 60 || exit 1
   sleep 1
  done
  echo 'CREATE TABLE paired_metrics(receipt_hash FixedString(64),ctr Decimal(9,6),cpc_usd Decimal(9,6),roas Decimal(9,6)) ENGINE=MergeTree ORDER BY tuple()' | paired_sql
  apply_sql "$supply" ../../../ssp/scripts/synthetic/seal.sql
  for side in "$supply" "$demand";do apply_sql "$side" paired.sql;done
  set -- -covermode=atomic -coverprofile="$PRIVATE_ASSETS/paired.out" -coverpkg=github.com/songfei1983/open-ads/identity/watermark/cohort,github.com/songfei1983/open-ads/dmp/synthetic,github.com/songfei1983/open-ads/dmp/internal/dmp/application/consent
 fi
fi
if [ "$case_name" = TestPublisherWin ]; then
 profile="$PRIVATE_ASSETS/supply.out"
 set -- -covermode=atomic -coverprofile="$profile" -coverpkg=github.com/songfei1983/open-ads/ssp/synthetic
fi
if [ "$brand" = yes ];then
 case_name=TestPaidBrand
 . ./paid-brand.inc
 tags=$tags,qualitylive,consentlive
fi
go test "$@" -tags "$tags" -race -count=1 -v -run "^${case_name}$" ../../internal/dsp/control
if [ "$brand" = yes ];then
 test "$(echo "SELECT COUNT(*) FROM brand_receipt" | brand_sql)" = 2
 test "$(echo "SELECT COUNT(*) FROM brand_receipt WHERE outcome='review'" | brand_sql)" = 2
fi
if [ "$case_name" = TestPublisherWin ] || [ "$brand" = yes ]; then
 awk 'NF == 3 && index($1,"github.com/songfei1983/open-ads/ssp/synthetic/")==1 {
   total += $2; if ($3 > 0) hit += $2
 } END {
   print "ssp/synthetic live:", hit "/" total
   if (!total || hit * 100 < total * 85) exit 1
 }' "$profile"
fi
if reason=$(apply_sql "$demand" 000004_delivery.down.sql 2>&1); then exit 1; fi
printf '%s\n' "$reason" | grep '1644.*retain synthetic delivery audit'

if [ "$measurement" = yes ]; then . ./measurement.inc; fi
if [ "$report" = yes ]; then . ./report.inc; fi
if [ "$REPORT_WITHDRAW" = yes ];then . ./withdraw.inc
elif [ "$paired" = yes ];then
 . ./check-paired.inc
 awk 'NF==3 && index($1,"/watermark/cohort/"){n+=$2;if($3>0)h+=$2} END{print "paired",h "/" n;if(!n||100*h<85*n)exit 1}' "$PRIVATE_ASSETS/paired.out"
elif [ "$admission" = yes ];then
 awk 'NF==3 && index($1,"/dmp/synthetic/admission.go:"){n+=$2;if($3>0)h+=$2} END{print "report admission",h "/" n;if(!n||100*h<85*n)exit 1}' "$PRIVATE_ASSETS/grant.out"
elif [ "$grant" = yes ];then . ./metrics.inc;fi
