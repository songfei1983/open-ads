#!/bin/sh
# Disposable database only. No published port or host volume.
set -eu
cd "$(dirname "$0")"
id=$(docker run --rm -d --network none -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=consent -e MARIADB_USER=probe -e MARIADB_PASSWORD="$(openssl rand -hex 24)" mariadb:13.1)
trap 'docker stop "$id" >/dev/null' EXIT
n=0
until docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1;do
 n=$((n+1));test "$n" -lt 60 || exit 1
 sleep 1
done
sql(){
 docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -BN -uprobe consent'
}
sql <consent.sql
sql <<'SQL'
INSERT INTO synthetic_consent(tenant,subject_ref,deny_epoch,denied)
VALUES ('a',REPEAT('a',64),2,1),('b',REPEAT('a',64),2,1),('a',REPEAT('b',64),2,1);
SQL
insert="INSERT INTO synthetic_withdrawal_task(tenant,subject_ref,scope_digest,deny_epoch,action)"
key="'a',REPEAT('a',64),REPEAT('b',64),2"
enqueue="$insert VALUES ($key,'erase_metrics')"
echo "$enqueue" | sql
reject(){
 if err=$(echo "$1" | sql 2>&1);then exit 1;fi
 echo "$err" | grep -q "ERROR $2 "
}
reject "$enqueue" 1062
reject "$insert VALUES ($key,'delete_ledger')" 4025
reject "$insert VALUES ($key,'delete_audit')" 4025
reject "$insert VALUES ('a',REPEAT('a',64),REPEAT('b',64),0,'erase_metrics')" 4025
reject "UPDATE synthetic_withdrawal_task SET state='unknown'" 4025
replay="$enqueue ON DUPLICATE KEY UPDATE state=state"
echo "$replay" | sql
test "$(echo 'SELECT state FROM synthetic_withdrawal_task' | sql)" = pending
sql <<SQL
UPDATE synthetic_withdrawal_task SET state='confirmed';
$replay;
$insert VALUES
 ($key,'revoke_export'),
 ('b',REPEAT('a',64),REPEAT('b',64),2,'erase_metrics'),
 ('a',REPEAT('b',64),REPEAT('b',64),2,'erase_metrics'),
 ('a',REPEAT('a',64),REPEAT('c',64),2,'erase_metrics'),
 ('a',REPEAT('a',64),REPEAT('b',64),1,'erase_metrics');
SQL
test "$(echo "SELECT CONCAT(COUNT(*),'/',SUM(state='confirmed')) FROM synthetic_withdrawal_task" | sql)" = 6/1
echo 'PASS unique key, pending/confirmed replay, five independent dimensions and invalid writes'
