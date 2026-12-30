# Disposable receiver intent store and independent financial checks.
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
start_intent_store(){
INTENT_PASSWORD=$(openssl rand -hex 24)
receiver=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=receiver -e MARIADB_USER=probe -e MARIADB_PASSWORD="$INTENT_PASSWORD" mariadb:13.1)
ids="$ids $receiver"
wait_db "$receiver"
apply_sql "$receiver" receiver.sql
INTENT_ADDR=$(docker port "$receiver" 3306/tcp)
export INTENT_PASSWORD INTENT_ADDR
export CONSENT_PASSWORD="$RBAC_LIVE_PASSWORD" CONSENT_SQL="$REPORT_DB" CONSENT_CACHE="$DELIVERY_ADDR"
}
