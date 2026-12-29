#!/bin/sh
set -eu
cd "$(dirname "$0")"
if [ "${1:-}" = "--agency" ]; then exec sh ./agency.sh; fi
. ../../../identity/rbac/synthetic-db.sh
for file in ../../../identity/migrations/00000[456]_*.up.sql; do apply_sql "$iam" "$file"; done
# SPEC-02 frozen scenarios. Keep unimplemented entries visible in every report.
evidence=$(mktemp -d "${TMPDIR:-/tmp}/spec02-e2e.XXXXXXXX")
echo "$evidence"
if ! go test -race -count=1 -tags consolelive,ownere2e -v -run '^TestFrozenOwner$' ../.. >"$evidence/owner.log" 2>&1; then
 cat "$evidence/owner.log"
 exit 1
fi
cat "$evidence/owner.log"
grep -q '^--- PASS: TestFrozenOwner ' "$evidence/owner.log"
if grep -q '^--- SKIP:' "$evidence/owner.log"; then exit 1; fi
echo 'SPEC-02 1/4 owner PASS | agency, publisher, finance pending (partial runner)'
