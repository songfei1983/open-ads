offline=$(docker run --rm -d --network none -e MARIADB_ROOT_PASSWORD="$RBAC_LIVE_PASSWORD" mariadb:13.1)
ids="$ids $offline"
wait_db "$offline"
baseline(){
 docker exec -i "$offline" sh -c 'MYSQL_PWD="$MARIADB_ROOT_PASSWORD" mariadb -uroot -BN'
}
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
