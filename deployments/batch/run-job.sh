#!/bin/sh
set -eu

job="${1:?usage: run-job.sh <analytics>}"

# Do not queue runs inside one container if the previous tick is still busy.
exec 9>/tmp/batch.lock
if ! flock -n 9; then
  echo "batch: previous run is still active; skipping $job"
  exit 0
fi

# Also exclude another batch replica (or a manual runner using this script).
lock_key="batch:lock:$job"
token="$(hostname):$$:$(cat /proc/sys/kernel/random/uuid)"
valkey() {
  VALKEYCLI_USER="$VALKEY_USER" VALKEYCLI_AUTH="$VALKEY_PASSWORD" \
    valkey-cli -h "$VALKEY_HOST" -p "${VALKEY_PORT:-6379}" "$@"
}
reply="$(valkey SET "$lock_key" "$token" NX EX "${BATCH_LOCK_TTL_SECONDS:-300}")"
if [ "$reply" != "OK" ]; then
  echo "batch: $job is already running elsewhere; skipping"
  exit 0
fi
release() {
  valkey EVAL 'if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) else return 0 end' \
    1 "$lock_key" "$token" >/dev/null || echo "batch: failed to release $lock_key" >&2
}
trap release EXIT
trap 'exit 143' INT TERM

case "$job" in
  analytics)
    echo "batch: refreshing analytics snapshot"
    python3 -B -u /app/deployments/demo/analytics.py
    ;;
  *)
    echo "batch: unknown job: $job" >&2
    exit 2
    ;;
esac
