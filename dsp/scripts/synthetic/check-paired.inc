# Isolated test observer. Never return analytics data on the HTTP listener.
for table in synthetic_raw synthetic_events; do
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
