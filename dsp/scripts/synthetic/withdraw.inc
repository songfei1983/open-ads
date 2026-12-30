# Compare source amounts and delivery history without logging identifiers.
. ./erase-store.inc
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
start_intent_store
GOFLAGS=-mod=readonly go -C ../../../dmp test -tags consentlive,reportlive -race -count=1 -covermode=atomic -coverprofile="$PRIVATE_ASSETS/erase.out" -v -run '^TestEraseDelivery$' ./internal/dmp/application/consent
expected=2
receipts=1
if [ "$LOSE_WITNESS" = yes ]; then expected=1;receipts=0;fi
test "$(echo "SELECT count(),uniqExact(claim),countIf(status='applied') FROM erase_journal" | shadow)" = "$(printf '%s\t1\t%s' "$expected" "$receipts")"
test "$(docker exec "$receiver" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe -BN receiver -e "SELECT count(*),count(receipt) FROM intents"')" = "$(printf '1\t%s' "$receipts")"
test "$(echo 'SELECT count() FROM metrics' | shadow)" = 0
retained > "$PRIVATE_ASSETS/retained.after"
cmp "$PRIVATE_ASSETS/retained.before" "$PRIVATE_ASSETS/retained.after"
echo 'PASS restricted read/export denied; dedicated analytics rows 1 -> 0'
