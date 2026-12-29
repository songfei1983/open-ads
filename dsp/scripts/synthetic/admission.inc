# Separate disposable projection endpoint. Keep the offline reference offline.
projector=$(docker run --rm -d -p 127.0.0.1::8123 -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$RBAC_LIVE_PASSWORD" clickhouse/clickhouse-server:26.9-alpine)
ids="$ids $projector"
project_sql(){
 docker exec -i "$projector" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery'
}
n=0
until echo 'SELECT 1' | project_sql >/dev/null 2>&1; do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
done
project_sql < ../../../ssp/scripts/synthetic/analytics.sql
PROJECTION_CH=$(docker port "$projector" 8123/tcp)
export PROJECTION_CH
