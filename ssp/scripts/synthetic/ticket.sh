#!/bin/sh
# Disposable offline database. Never accepts a DSN or a volume.
set -eu
cd "$(dirname "$0")"
id=$(docker run --rm --pull=never -d --network none -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
 -e MARIADB_DATABASE=probe -e MARIADB_USER=probe -e MARIADB_PASSWORD="$(openssl rand -hex 24)" mariadb:13.1)
trap 'docker stop "$id" >/dev/null' EXIT
n=0
until docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; do
 n=$((n+1))
 [ "$n" -lt 60 ] || exit 1
 sleep 1
done
sql(){
 docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -BN -uprobe probe'
}
reject(){
 if output=$(echo "$2" | sql 2>&1); then echo "unexpected success"; exit 1; fi
 echo "$output" | grep -F "ERROR $1 " || { echo "$output"; exit 1; }
}
sql < ticket.sql
sql <<'SQL'
INSERT INTO synthetic_ticket VALUES
 ('a','t','site','pub','adv','original',1,2,1),
 ('b','t','site','pub','adv','original',1,2,1);
SQL
action="INSERT INTO synthetic_ticket_action (tenant_id,ticket_id,version,result,request_id,evidence,actor,membership,epoch) VALUES"
reject 1644 "$action ('a','t',3,'review','r','x','p','m',1)"
reject 4025 "$action ('a','t',2,'review','r','x','p','m',1)"
echo "$action ('a','t',2,'block','r','x','p','m',1)" | sql
reject 1062 "$action ('a','t',2,'allow','new','x','q','n',1)"
reject 1062 "$action ('a','t',3,'review','r','y','q','n',2)"
reject 1062 "$action ('a','t',3,'review','s','y','p','n',2)"
reject 1644 "UPDATE synthetic_ticket_action SET evidence='fake'"
reject 1644 "DELETE FROM synthetic_ticket_action"
reject 1644 "UPDATE synthetic_ticket SET evidence='fake'"
reject 1644 "UPDATE synthetic_ticket SET version=version+1 WHERE tenant_id=CAST(0x61 AS BINARY(16))"
echo "START TRANSACTION; $action ('a','t',3,'review','s','y','q','n',2); ROLLBACK" | sql
check(){
 result=$(echo "SELECT GROUP_CONCAT(CONCAT(LEFT(tenant_id,1),version) ORDER BY tenant_id), (SELECT COUNT(*) FROM synthetic_ticket_action) FROM synthetic_ticket" | sql)
 echo "$result"
 [ "$result" = "$(printf '%s\t%s' "$1" "$2")" ]
}
check a2,b1 1
echo "$action ('b','t',2,'allow','r','x','p','m',1),('a','t',3,'review','s','y','q','n',2),('a','t',4,'allow','z','w','v','o',3)" | sql
check a4,b2 4
