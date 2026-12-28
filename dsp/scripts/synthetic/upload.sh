#!/bin/sh
# Dedicated primaries with independent ephemeral volumes and loopback ports.
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$demand" "$file"; done
apply_sql "$demand" ../../../deployments/mariadb-init/03-seed-sandbox-tenant.sql
apply_sql "$demand" 000001_campaign.up.sql
for file in ../../../identity/migrations/00000[456]_*.up.sql; do apply_sql "$iam" "$file"; done
apply_sql "$demand" 000002_upload.up.sql
apply_sql "$demand" 000002_upload.down.sql
apply_sql "$demand" 000002_upload.up.sql
go test -tags draftlive -race -count=1 -v -run '^TestScopedUploadLive$' ../../internal/dsp/control
if reason=$(apply_sql "$demand" 000002_upload.down.sql 2>&1); then exit 1; fi
printf '%s\n' "$reason" | grep '1644.*retain synthetic upload audit'
