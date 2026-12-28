#!/bin/sh
# Dedicated primaries with independent ephemeral volumes and loopback ports.
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$demand" "$file"; done
apply_sql "$demand" ../../../deployments/mariadb-init/03-seed-sandbox-tenant.sql
apply_sql "$demand" 000001_campaign.up.sql
apply_sql "$demand" 000001_campaign.down.sql
apply_sql "$demand" 000001_campaign.up.sql
go test -tags draftlive -race -count=1 -v -run '^TestDraftLive$' ../../internal/dsp/control
for cid in $ids; do docker restart "$cid" >/dev/null; done
for cid in $ids; do wait_db "$cid"; done
ports
go test -tags draftlive -race -count=1 -v -run '^TestDraftRestart$' ../../internal/dsp/control
if reason=$(apply_sql "$demand" 000001_campaign.down.sql 2>&1); then
  echo 'unexpected removal of audit receipts' >&2
  exit 1
fi
printf '%s\n' "$reason" | grep '1644.*retain synthetic campaign audit'
