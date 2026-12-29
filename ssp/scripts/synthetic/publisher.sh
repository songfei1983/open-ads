#!/bin/sh
# SPEC-02 frozen publisher journey. Each stage owns disposable stores.
set -eu
cd "$(dirname "$0")/../../.."
run_stage() {
  script=$1
  expected=$2
  shift 2
  out=$(mktemp "${TMPDIR:-/tmp}/publisher-stage.XXXXXXXX")
  echo "Evidence $out"
  if ! sh "$script" "$@" > "$out" 2>&1; then
    tail -30 "$out"
    exit 1
  fi
  if grep -Eq -- '--- (FAIL|SKIP):' "$out"; then exit 1; fi
  for name in $expected; do
    test "$(grep -Fc -- "--- PASS: $name (" "$out")" -eq 1 || exit 1
    echo "PASS $name"
  done
}
run_stage dsp/scripts/synthetic/worker.sh 'TestPausedWorkerLive TestPublisherWin TestPublisherWin/provision TestPublisherWin/attribution/0 TestPublisherWin/attribution/1' --win
run_stage ssp/scripts/synthetic/browser.sh 'TestPublisherBrowser TestInventoryBrowser'
