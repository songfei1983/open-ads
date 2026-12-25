#!/bin/sh
set -eu

# Refresh as soon as the healthy dependencies are available, then hand over to
# cron. A failed first attempt is retried by the next cron tick.
if ! /usr/local/bin/run-job.sh analytics; then
  echo "batch: initial analytics refresh failed; cron will retry" >&2
fi
exec crond -f -l 2
