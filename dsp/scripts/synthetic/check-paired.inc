# Isolated test observer. Never return analytics data on the HTTP listener.
for table in synthetic_raw synthetic_events; do
 checks=$(project_sql <<SQL
SELECT countIf(NOT JSONExtractBool(payload,'synthetic')),
 countIf(NOT hasAll(['synthetic','schema_version','source','tenant','event_id','event_type','auction_id','imp_id','bid_id','currency','amount_micros','occurred_at','received_at','config_version','policy_version','model_version','experiment_version','consent_decision_ref','conversion_event_id'], JSONExtractKeys(payload))),
 countIf(NOT JSONHas(payload,'consent_decision_ref') OR toString(JSONType(payload,'consent_decision_ref'))!='Null'),
 countIf(multiSearchAny(payload,['synthetic-sports','secret@example.test','192.0.2.7','receipt-canary','consent-canary'])) FROM $table
SQL
 )
 if [ "$checks" != "$(printf '0\t0\t0\t0')" ];then
  echo "failed $table synthetic/keys/reference/canaries $checks";exit 1
 fi
 project_sql >"$PRIVATE_ASSETS/$table.counts" <<SQL
SELECT countIf(source='ssp' AND JSONExtractString(payload,'event_type')='impression'),
 countIf(source='ssp' AND JSONExtractString(payload,'event_type')='click'),
 sumIf(JSONExtractInt(payload,'amount_micros'),source='ssp'),
 countIf(source='dsp'),sumIf(JSONExtractInt(payload,'amount_micros'),source='dsp'),
 countIf(JSONHas(payload,'click_ref') OR JSONHas(payload,'subject_ref')),count()
 FROM $table GROUP BY tenant ORDER BY tenant FORMAT TSV
SQL
 awk 'NF!=7 || $1!=2 || $2!=3-NR || $3!=2000 || $4!=2 || $5!=5000 || $6!=0 || $7!=7-NR {exit 1}
 END{if(NR!=2)exit 1}' "$PRIVATE_ASSETS/$table.counts"
done
cmp "$PRIVATE_ASSETS/synthetic_raw.counts" "$PRIVATE_ASSETS/synthetic_events.counts"
echo "PASS paired ClickHouse counts and amounts"
echo 'SELECT ctr,cpc_usd,roas FROM paired_metrics FORMAT TSV' | paired_sql >"$PRIVATE_ASSETS/receipt.tsv"
awk 'NF!=3 || $1!=0.5 || $2!=0.002 || $3!=2.5 {exit 1} END{if(NR!=1)exit 1}' "$PRIVATE_ASSETS/receipt.tsv"
echo 'PASS one internal aggregate'
for format in TSV CSV;do
 if docker exec "$PAIRED_RECEIVER" sh -c 'clickhouse-client --user restricted --password "$RESTRICTED_PASSWORD" --query "SELECT * FROM paired_metrics FORMAT $1"' check "$format" >"$PRIVATE_ASSETS/$format.rows" 2>"$PRIVATE_ASSETS/$format.err";then exit 1;fi
 test ! -s "$PRIVATE_ASSETS/$format.rows"
 grep -q 'SELECT ON default.paired_metrics.*ACCESS_DENIED' "$PRIVATE_ASSETS/$format.err"
done
echo 'PASS closed event fields and restricted aggregate'
. ./erase-store.inc
retained > "$PRIVATE_ASSETS/retained.before"
echo "CREATE TABLE erase_journal(claim String,status String,proof String) ENGINE=MergeTree ORDER BY (claim,status)" | paired_sql
start_intent_store
export REPORT_CH="$PAIRED_RECEIVER"
GOFLAGS=-mod=readonly go -C ../../../dmp test -tags consentlive,reportlive -race -count=1 -covermode=atomic -coverprofile="$PRIVATE_ASSETS/paired-erase.out" -v -run '^TestPairedErase$' ./internal/dmp/application/consent
test "$(echo 'SELECT count() FROM paired_metrics' | paired_sql )
 if [ "$checks" != "$(printf '0\t0\t0\t0')" ];then
  echo "failed $table synthetic/keys/reference/canaries $checks";exit 1
 fi
test "$(echo "SELECT count(),uniqExact(claim),countIf(status='applied') FROM erase_journal" | paired_sql)" = "$(printf '2\t1\t1')"
retained > "$PRIVATE_ASSETS/retained.after"
cmp "$PRIVATE_ASSETS/retained.before" "$PRIVATE_ASSETS/retained.after"
echo 'PASS isolated paired aggregate 1 -> 0 with ledger and handoffs retained'
