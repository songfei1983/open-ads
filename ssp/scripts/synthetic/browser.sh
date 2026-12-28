#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$supply" "$file"; done
apply_sql "$supply" 000001_publish.up.sql
dir=$(mktemp -d "${TMPDIR:-/tmp}/publisher.XXXXXXXX")
SYNTHETIC_CONSOLE_TEST="$dir/console.test"
export SYNTHETIC_CONSOLE_TEST
go test -race -tags consolelive,publisherbrowser -c -o "$SYNTHETIC_CONSOLE_TEST" ../../../console
go test -race -tags inventorylive,publisherbrowser -count=1 -run '^TestInventoryBrowser$' -v ../../internal/ssp/control
