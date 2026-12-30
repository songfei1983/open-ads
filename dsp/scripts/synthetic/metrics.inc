# Trusted verifier only. The isolated ClickHouse has one dedicated tenant sink.
# Read the legacy query on the quiescent snapshot, without copying keys to CH.
. ./report-db.inc
test "$(echo 'SELECT count() FROM metrics' | shadow)" = 1
shadow <<'SQL'
CREATE VIEW mixed AS
 SELECT * FROM metrics
 UNION ALL SELECT * REPLACE (toUInt8(0) AS synthetic) FROM metrics
 UNION ALL SELECT * REPLACE (toUInt16(2) AS version) FROM metrics
 UNION ALL SELECT * REPLACE ('EUR' AS currency) FROM metrics;
SQL
test "$(echo 'SELECT count() FROM mixed' | shadow)" = 4
legacy=../../../deployments/demo/performance.sql
for delta in 0 -1 604799999999 604800000000; do
 case "$delta" in
  0|604799999999) revenue=5000; ratio=2.5 ;;
  *) revenue=0; ratio=0 ;;
 esac
 {
  echo "SET time_zone='+00:00'; SET @daily=0;"
  if [ "$delta" = 0 ];then
   cat "$legacy"
  else
   # Boundary controls only. Change the clock in a view, never ledger or orders.
   echo "CREATE OR REPLACE VIEW dsp_db.boundary_orders AS SELECT tenant_id,advertiser_id,order_key,event_version,click_ref,TIMESTAMPADD(MICROSECOND,$delta,purchased_at) AS purchased_at,currency,gross_micros,refunded_micros FROM dsp_db.dsp_conversion;"
   sed 's/dsp_db\.dsp_conversion/dsp_db.boundary_orders/g' "$legacy"
  fi
 } | baseline | cut -f4- > "$PRIVATE_ASSETS/base.$delta"
 awk -v net="$revenue" -v roas="$ratio" 'BEGIN{OFS="\t"}
  $1!="USD"||$2!=2||$6!=2000{exit 1}
  $3==0{if($7!=0||$11!="NULL")exit 1;empty++}
  $3==1{if($7!=net||$13!=roas||$8!=0.5||$11!=0.002)exit 1;seen++;print $2,$3,$6,$7,$8+0,$11+0,$13+0}
  END{if(seen!=1||empty!=1||NR!=2)exit 1}' "$PRIVATE_ASSETS/base.$delta" > "$PRIVATE_ASSETS/want.$delta"
 shadow > "$PRIVATE_ASSETS/got.$delta" <<SQL
SELECT imps,clicks,cost,credited,clicks/nullIf(imps,0),cost/nullIf(clicks*1000000,0),credited/nullIf(cost,0)
FROM (SELECT imps,clicks,cost,if(lag_us+($delta)>=0 AND lag_us+($delta)<604800000000,net,0) AS credited
 FROM mixed WHERE version=1 AND synthetic=1 AND currency='USD');
SQL
 diff -u "$PRIVATE_ASSETS/want.$delta" "$PRIVATE_ASSETS/got.$delta"
 echo "PASS delta_us=$delta revenue=$revenue ROAS=$ratio"
done
unknown=$(echo "SELECT isNull(clicks/nullIf(imps,0)),isNull(cost/nullIf(clicks*1000000,0)),isNull(net/nullIf(cost,0)) FROM (SELECT 0 AS clicks,0 AS imps,0 AS cost,net FROM metrics)" | shadow)
test "$unknown" = "$(printf '1\t1\t1')"
echo "PASS zero denominators unknown"
