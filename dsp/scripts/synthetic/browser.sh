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
apply_sql "$demand" 000003_publication.up.sql
case "${BROWSER_CASE:-TestDelegatedBrowser}" in
 TestDelegatedBrowser|TestPublicationBrowser) ;;
 *) exit 1 ;;
esac
dir=$(mktemp -d "${TMPDIR:-/tmp}/draft.XXXXXXXX")
SYNTHETIC_CONSOLE_TEST="$dir/console.test"
export SYNTHETIC_CONSOLE_TEST
go test -race -tags consolelive,draftbrowser -c -o "$SYNTHETIC_CONSOLE_TEST" ../../../console
go test -race -tags draftlive,draftbrowser -count=1 -run "^${BROWSER_CASE:-TestDelegatedBrowser}$" -v ../../internal/dsp/control
