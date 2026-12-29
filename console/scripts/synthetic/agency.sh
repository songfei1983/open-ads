#!/bin/sh
# The worker stage links both halves across a restart on the same primaries.
# Independent regressions cannot replace either concurrent delivery case.
set -eu
cd "$(dirname "$0")/../../.."
evidence=$(mktemp -d "${TMPDIR:-/tmp}/spec02-agency.XXXXXXXX")
echo "$evidence"
revision=$(git rev-parse HEAD)
echo "$revision" > "$evidence/revision"
check_revision(){
 [ "$(git rev-parse HEAD)" = "$revision" ] && [ -z "$(git -c core.fsmonitor=false status --porcelain)" ] || {
  echo "candidate changed or dirty" >&2
  exit 1
 }
}
stage(){
 check_revision
 name=$1
 script=$2
 shift 2
 log="$evidence/$name.log"
 if ! sh "$script" > "$log" 2>&1; then
  tail -30 "$log"
  exit 1
 fi
 if grep -Eq '^[[:space:]]*--- (SKIP|FAIL):' "$log"; then exit 1; fi
 for test in "$@"; do
  [ "$(grep -Fc -- "--- PASS: $test (" "$log")" = 1 ] || {
   echo "$name missing or repeated $test" >&2
   exit 1
  }
 done
 echo "$name checked $*"
}
stage delegation dsp/scripts/synthetic/delegation.sh TestDraftDelegation
stage upload dsp/scripts/synthetic/upload.sh TestScopedUploadLive
stage publication dsp/scripts/synthetic/publication.sh TestPublicationLive TestPublicationRestart
export BROWSER_CASE=TestPublicationBrowser
stage browser dsp/scripts/synthetic/browser.sh TestPublicationBrowser
stage worker dsp/scripts/synthetic/worker.sh TestPausedWorkerLive TestPausedWorkerLive/simultaneous/A TestPausedWorkerLive/simultaneous/B TestPausedWorkerRestart TestPausedWorkerRestart/delivery/A TestPausedWorkerRestart/delivery/B
stage media ssp/scripts/synthetic/check.sh TestInventoryLive TestPublisherSupplyLive TestPublisherSupplyLive/simultaneous/A TestPublisherSupplyLive/simultaneous/B TestInventoryRestart
stage budget dsp/scripts/synthetic/budget.sh TestTenantHTTPBid TestSSPTenantLoss TestTenantBidHolds
check_revision
echo "SPEC-02 agency PASS at $revision (synthetic signed loss only, publisher and finance pending)"
