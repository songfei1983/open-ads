#!/bin/sh
# One frozen finance journey. Fail on an absent, skipped or failed stage.
set -eu
cd "$(dirname "$0")"
log=$(mktemp "${TMPDIR:-/tmp}/finance-stage.XXXXXXXX")
echo "Evidence $log"
if ! sh worker.sh --finance > "$log" 2>&1; then
  tail -30 "$log"
  exit 1
fi
if grep -Eq -- '--- (SKIP|FAIL):' "$log"; then exit 1; fi
for name in TestPausedWorkerLive TestFrozenFinance TestFrozenFinance/concurrent/A TestFrozenFinance/concurrent/B; do
  test "$(grep -Fc -- "--- PASS: $name (" "$log")" -eq 1 || exit 1
  echo "PASS $name"
done
