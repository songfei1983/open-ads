#!/bin/sh
# One disposable database. No host data or persistent user volumes.
set -eu
cd "$(dirname "$0")"
RBAC_LIVE_PASSWORD=$(openssl rand -hex 24)
export RBAC_LIVE_PASSWORD
id=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 \
  -e MARIADB_DATABASE=iam -e MARIADB_USER=probe -e MARIADB_PASSWORD="$RBAC_LIVE_PASSWORD" mariadb:13.1)
trap 'docker stop "$id" >/dev/null' EXIT
n=0
until docker exec "$id" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; do
  n=$((n+1))
  [ "$n" -lt 60 ] || exit 1
  sleep 1
done
RBAC_LIVE_ADDR=$(docker port "$id" 3306/tcp)
export RBAC_LIVE_ADDR
for file in ../migrations/00000[123456]_*.up.sql; do
  docker exec -i "$id" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe iam' <"$file"
done
evidence=$(mktemp -d "${TMPDIR:-/tmp}/rbac-live.XXXXXXXX")
echo "RBAC evidence: $evidence"
if ! go test -race -tags rbaclive -count=1 -v -covermode=atomic -coverprofile="$evidence/rbac.out" . >"$evidence/live.log" 2>&1; then
  cat "$evidence/live.log"
  exit 1
fi
cat "$evidence/live.log"
python3 - "$evidence" <<'PYTHON'
from pathlib import Path
import runpy
import sys

folder = Path(sys.argv[1])
log = (folder / 'live.log').read_text()
required = {'TestLiveOrganization', 'TestLiveRevocation', 'TestLiveGrant',
            'TestLiveCreate', 'TestLiveCatalog', 'TestLiveDecision',
            'TestLiveDenial', 'TestLiveRemove', 'TestRaceGrantRemoval',
            'TestRevokeCreateReplay', 'TestOpenAPIRoutes'}
passed = {line.split()[2] for line in log.splitlines() if line.startswith('--- PASS: ')}
if required - passed or '--- SKIP:' in log:
    raise SystemExit(f'Missing or skipped checks: {sorted(required - passed)}')
coverage = runpy.run_path('../../deployments/scripts/core-coverage.py')
hit, size = coverage['summarize'](folder).get('identity/rbac', (0, 0))
print(f'identity/rbac live: {hit}/{size} statements, {len(passed)} passed')
if not size or hit * 100 < size * 85:
    raise SystemExit('identity/rbac live coverage below 85%')
PYTHON
