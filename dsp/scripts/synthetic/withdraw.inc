# Compare source amounts and delivery history without logging identifiers.
retained(){
 docker exec -i "$report_db_id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe -BN consent' <<'SQL'
SELECT state,COUNT(*),BIT_XOR(CRC32(ticket)) FROM synthetic_handoff GROUP BY state ORDER BY state;
SQL
 for side in "$supply" "$demand";do
  table=publisher_payable_ledger
  if [ "$side" = "$demand" ];then table=advertiser_spend_ledger;fi
  echo "SELECT COUNT(*),SUM(amount_micros) FROM $table GROUP BY tenant_id ORDER BY tenant_id" | docker exec -i "$side" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe -BN "$MARIADB_DATABASE"'
 done
}
retained > "$PRIVATE_ASSETS/retained.before"
# Require one fully drained tombstone and one unresolved control.
state=$(docker exec "$report_db_id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe -BN consent -e "SELECT count(*) FROM synthetic_consent WHERE denied=1 AND deny_epoch=2 AND measurement_bytes IS NULL AND scope_bytes IS NULL"')
test "$state" = 2
# Only this invocation's network-disabled, single-subject ClickHouse.
test "$(echo 'SELECT count() FROM metrics' | shadow)" = 1
for format in TSV CSV;do
 if docker exec "$ch" sh -c 'clickhouse-client --user restricted --password "$RESTRICTED_PASSWORD" --query "SELECT * FROM metrics FORMAT $1"' check "$format" >"$PRIVATE_ASSETS/$format.rows" 2>"$PRIVATE_ASSETS/$format.err";then exit 1;fi
 test ! -s "$PRIVATE_ASSETS/$format.rows"
 grep -q 'SELECT ON default.metrics.*ACCESS_DENIED' "$PRIVATE_ASSETS/$format.err"
done
echo "CREATE TABLE erase_journal(claim String,status String,proof String) ENGINE=MergeTree ORDER BY (claim,status)" | shadow
INTENT_PASSWORD=$(openssl rand -hex 24)
receiver=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=receiver -e MARIADB_USER=probe -e MARIADB_PASSWORD="$INTENT_PASSWORD" mariadb:13.1)
ids="$ids $receiver"
wait_db "$receiver"
apply_sql "$receiver" receiver.sql
INTENT_ADDR=$(docker port "$receiver" 3306/tcp)
export INTENT_PASSWORD INTENT_ADDR
export CONSENT_PASSWORD="$RBAC_LIVE_PASSWORD" CONSENT_SQL="$REPORT_DB" CONSENT_CACHE="$DELIVERY_ADDR"
go test -tags consentlive,reportlive -race -count=1 -covermode=atomic -coverprofile="$PRIVATE_ASSETS/erase.out" -v -run '^TestEraseDelivery$' ../../../dmp/internal/dmp/application/consent
expected=2
receipts=1
if [ "$LOSE_WITNESS" = yes ]; then expected=1;receipts=0;fi
test "$(echo "SELECT count(),uniqExact(claim),countIf(status='applied') FROM erase_journal" | shadow)" = "$(printf '%s\t1\t%s' "$expected" "$receipts")"
test "$(docker exec "$receiver" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe -BN receiver -e "SELECT count(*),count(receipt) FROM intents"')" = "$(printf '1\t%s' "$receipts")"
test "$(echo 'SELECT count() FROM metrics' | shadow)" = 0
retained > "$PRIVATE_ASSETS/retained.after"
cmp "$PRIVATE_ASSETS/retained.before" "$PRIVATE_ASSETS/retained.after"
echo 'PASS restricted read/export denied; dedicated analytics rows 1 -> 0'
