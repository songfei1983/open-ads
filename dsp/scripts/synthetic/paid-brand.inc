# Sourced only for --brand-win. Dedicated consent and inbox stores.
start_db consent
consent_id=$id
DSP_PASSWORD=$(openssl rand -hex 24)
peer=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=inbox -e MARIADB_DATABASE=inbox -e MARIADB_PASSWORD="$DSP_PASSWORD" mariadb:13.1)
ids="$ids $peer"
wait_db "$consent_id"
wait_db "$peer"
apply_sql "$consent_id" ../../../dmp/scripts/synthetic/consent.sql
brand_sql(){
 docker exec -i "$peer" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -uinbox inbox'
}
echo "CREATE TABLE brand_receipt(ticket BINARY(64) PRIMARY KEY,outcome VARBINARY(8) NOT NULL CHECK(outcome IN ('allow','review','block'))) ENGINE=InnoDB" | brand_sql
DSP_SQL=$(docker port "$peer" 3306/tcp)
CONSENT_SQL=$(docker port "$consent_id" 3306/tcp)
export CONSENT_SQL CONSENT_CACHE="$DELIVERY_ADDR" CONSENT_PASSWORD="$RBAC_LIVE_PASSWORD" DSP_SQL DSP_PASSWORD
export DSP_INBOX_BIN="$PRIVATE_ASSETS/inbox" PAID_AUTHORITY="$PRIVATE_ASSETS/authority"
go test -tags qualitylive,consentlive -race -covermode=atomic -cover -c -o "$DSP_INBOX_BIN" ../../internal/dsp/adapter/http
go -C ../../../dmp test -tags qualitylive,consentlive,paidbrand -race -c -o "$PAID_AUTHORITY" ./internal/dmp/application/consent
apply_sql "$iam" ../../../identity/rbac/ticket.sql
apply_sql "$supply" ../../../ssp/scripts/synthetic/ticket.sql
