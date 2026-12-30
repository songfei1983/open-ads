set --
if [ "$REPORT_WITHDRAW" = yes ]; then
 set -- --label openads.withdrawal=isolated-metrics-v1 -v "$PWD/restricted.xml:/etc/clickhouse-server/users.d/restricted.xml:ro" -e RESTRICTED_PASSWORD="$(openssl rand -hex 24)"
fi
ch=$(docker run "$@" --rm -d --network none -e CLICKHOUSE_USER=probe -e CLICKHOUSE_PASSWORD="$RBAC_LIVE_PASSWORD" clickhouse/clickhouse-server:26.9-alpine)
ids="$ids $ch"
shadow(){
 docker exec -i "$ch" sh -c 'clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --multiquery'
}
n=0
until echo 'SELECT 1' | shadow >/dev/null 2>&1;do
 n=$((n+1)); [ "$n" -lt 60 ] || exit 1
 sleep 1
done
