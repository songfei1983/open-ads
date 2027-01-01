#!/usr/bin/env bash
# Run from dsp/internal/dsp/frequency with the disposable frequency_live
# DSN, DSP migrations, frequency/inbox/attempt and reconcile.sql installed.
set -euo pipefail
: "${FREQUENCY_DSN:?isolated frequency_live required}"
d=$(mktemp -d "${TMPDIR:-/tmp}/frequency-restart.XXXXXXXX")
echo "Restart evidence: $d"
export FREQUENCY_RESTART_SYNC="$d/cache"
PAIR_PASSWORD=$(openssl rand -hex 24)
export PAIR_PASSWORD
cache=$(docker run --pull never --rm -d -p 127.0.0.1::6379 valkey/valkey:9.2-alpine valkey-server --requirepass "$PAIR_PASSWORD")
trap 'docker stop "$cache" > "$d/stopped"' EXIT
PAIR_VALKEY=$(docker port "$cache" 6379)
export PAIR_VALKEY
cli() { docker exec -e VALKEYCLI_AUTH="$PAIR_PASSWORD" "$cache" valkey-cli "$@"; }
generation() { cli INFO server | tr -d '\r' | sed -n 's/^run_id://p'; }
go test -race -v -count=1 -tags frequencylive,budgetpair -run '^TestReconcileReturn$' . >"$d/test.log" 2>&1 &
pid=$!
while [[ ! -f "$FREQUENCY_RESTART_SYNC.ready" ]]; do
    if ! kill -0 "$pid" 2>/dev/null; then cat "$d/test.log"; exit 1; fi
    sleep .1
done
old=$(generation)
test -n "$old"
test "$(cli SAVE)" = OK
docker restart "$cache" >/dev/null
for i in {1..50}; do
    if [[ $(cli PING) == PONG ]]; then break; fi
    sleep .1
done
new=$(generation)
test -n "$new"
test "$new" != "$old"
echo "old=$old new=$new restored=$(cli DBSIZE)"
test "$(cli DBSIZE)" = 3
printf %s "$(docker port "$cache" 6379)" >"$d/tmp"
mv "$d/tmp" "$FREQUENCY_RESTART_SYNC.addr"
result=0
wait "$pid" || result=$?
cat "$d/test.log"
exit "$result"
