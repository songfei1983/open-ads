# Offline snapshot of the quiescent synthetic sources. Neither serving account
# receives cross-database access. No host ports on the reporting databases.
offline=$(docker run --rm -d --network none -e MARIADB_ROOT_PASSWORD="$RBAC_LIVE_PASSWORD" mariadb:13.1)
ids="$ids $offline"
ch=$(docker run --rm -d --network none -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$RBAC_LIVE_PASSWORD" clickhouse/clickhouse-server:26.9-alpine)
ids="$ids $ch"
wait_db "$offline"
baseline(){
 docker exec -i "$offline" sh -c 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" mariadb -uroot -BN'
}
shadow(){
 docker exec -i "$ch" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery'
}
n=0
until echo 'SELECT 1' | shadow >/dev/null 2>&1;do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
done
copy_tables(){
 source_id=$1
 database=$2
 shift 2
 {
  echo "CREATE DATABASE $database; USE $database;"
  docker exec "$source_id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb-dump -uprobe --single-transaction --skip-triggers --hex-blob "$@"' copy "$database" "$@" && echo "SELECT 'complete';"
 } | baseline > "$PRIVATE_ASSETS/copy.log"
 grep -qx complete "$PRIVATE_ASSETS/copy.log"
}
copy_tables "$supply" ssp_db ssp_delivery_event ssp_click
copy_tables "$demand" dsp_db dsp_delivery_event advertiser_spend_ledger dsp_conversion
test "$(echo 'SELECT COUNT(*) FROM dsp_db.dsp_conversion' | baseline)" = 0
# Only public synthetic campaign dimensions, expense and the click clock leave
# the snapshot. No click reference, bid identifiers, token or order is exported.
baseline >"$PRIVATE_ASSETS/report.tsv" <<'SQL'
SET time_zone='+00:00';
SELECT LOWER(HEX(l.tenant_id)),LOWER(HEX(l.advertiser_id)),LOWER(HEX(l.campaign_id)),
 l.currency,i.schema_version,1,SUM(l.amount_micros),CAST(UNIX_TIMESTAMP(c.clicked_at)*1000000 AS SIGNED)
FROM dsp_db.advertiser_spend_ledger l
JOIN dsp_db.dsp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
 AND e.advertiser_id=l.advertiser_id AND e.campaign_id=l.campaign_id AND e.currency=l.currency
 AND e.event_type='billable' AND e.schema_version=1
JOIN ssp_db.ssp_delivery_event i ON i.tenant_id=e.tenant_id AND i.source_event_key=e.source_event_key
 AND i.event_type='impression' AND i.currency=l.currency AND i.schema_version=1
LEFT JOIN ssp_db.ssp_click c ON c.tenant_id=i.tenant_id AND c.impression_key=i.source_event_key
GROUP BY l.tenant_id,l.advertiser_id,l.campaign_id,l.currency,i.schema_version,i.event_id,c.clicked_at;
SQL
echo 'CREATE TABLE facts(tenant String,advertiser String,campaign String,currency String,version UInt16,synthetic UInt8,cost Int64,clicked Nullable(Int64)) ENGINE=Memory;' | shadow
{ echo 'INSERT INTO facts FORMAT TSV';sed 's/NULL$/\\N/' "$PRIVATE_ASSETS/report.tsv"; } | shadow
# Negative controls exist only in this ephemeral view, never in a serving table.
shadow <<'SQL'
CREATE VIEW mixed AS
 SELECT * FROM facts
 UNION ALL SELECT * REPLACE (toUInt8(0) AS synthetic) FROM facts
 UNION ALL SELECT * REPLACE (toUInt16(2) AS version) FROM facts
 UNION ALL SELECT * REPLACE ('EUR' AS currency) FROM facts;
SQL
test "$(echo 'SELECT count() FROM mixed' | shadow)" = 16
stamp=$(echo "SET time_zone='+00:00';SELECT CAST(UNIX_TIMESTAMP(clicked_at)*1000000 AS SIGNED) FROM ssp_db.ssp_click" | baseline)
for mature in 0 1;do
 cutoff=$((stamp+604800000000-1+mature))
 {
  echo "SET time_zone='+00:00'; SET @daily=0; SET timestamp=$cutoff/1000000.000000;"
  cat ../../../deployments/demo/performance.sql
 } | baseline > "$PRIVATE_ASSETS/base$mature"
 awk -v m="$mature" 'BEGIN{OFS="\t"} {if($4!="USD"||$5!=2||$7!=$6*m||$9!=2000||$8!=0||$10!=0||($6==1?($11!=0.5||$14!=0.002):($11!=0||$14!="NULL")))exit 1; clicks+=$6;print $1,$2,$3,$4,$5,$6,$7,$9,$11+0,($14=="NULL"?"unknown":$14+0)} END{if(NR!=2||clicks!=1)exit 1}' "$PRIVATE_ASSETS/base$mature" > "$PRIVATE_ASSETS/want$mature"
 shadow > "$PRIVATE_ASSETS/got$mature" <<SQL
SELECT tenant,advertiser,campaign,currency,count(),count(clicked),countIf(clicked+604800000000 <= $cutoff),sum(cost),
 count(clicked)/nullIf(count(),0),ifNull(toString(sum(cost)/nullIf(count(clicked)*1000000,0)),'unknown')
FROM mixed WHERE synthetic=1 AND version=1 AND currency='USD'
GROUP BY tenant,advertiser,campaign,currency ORDER BY tenant,advertiser,campaign,currency;
SQL
 diff -u "$PRIVATE_ASSETS/want$mature" "$PRIVATE_ASSETS/got$mature"
 echo "PASS UTC cutoff_us=$cutoff maturity=$mature"
done
