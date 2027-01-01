#!/usr/bin/env bash
# Local synthetic C comparison only. Requires cached images and modules.
set -euo pipefail
cd "$(dirname "$0")/../.."
export GOWORK=off GOPROXY=off GOFLAGS=-mod=readonly GOMAXPROCS=4
umask 077
out=$(mktemp -d "${TMPDIR:-/tmp}/oa05load.XXXXXXXX")
echo "Evidence $out"
db=
vk=
cleanup() {
  if [[ -n "$vk" ]]; then docker stop "$vk" >>"$out/stopped"; fi
  if [[ -n "$db" ]]; then docker stop "$db" >>"$out/stopped"; fi
}
trap cleanup EXIT
pw=$(openssl rand -hex 18)
db=$(docker run --pull never --rm -d -p 127.0.0.1::3306 -e MARIADB_ROOT_PASSWORD="$pw" -e MARIADB_DATABASE=frequency_live mariadb:13.1)
vk=$(docker run --pull never --rm -d -p 127.0.0.1::6379 valkey/valkey:9.2-alpine valkey-server --requirepass "$pw")
{
  git rev-parse HEAD
  date -u
  go version
  uname -sm
  if [[ $(uname) == Darwin ]]; then sysctl machdep.cpu.brand_string hw.logicalcpu hw.memsize; fi
  docker info --format '{{.NCPU}} {{.MemTotal}}'
  docker inspect --format '{{.Image}}' "$db" "$vk"
} >"$out/environment"
for i in {1..45}; do
  if docker exec "$db" healthcheck.sh --connect --innodb_initialized >>"$out/init" 2>&1; then break; fi
  if [[ $i == 45 ]]; then exit 1; fi
  sleep 1
done
sql() { docker exec -i -e MYSQL_PWD="$pw" "$db" mariadb -uroot frequency_live; }
for f in migrations/*.up.sql; do sql <"$f"; done
cat internal/dsp/frequency/testdata/{frequency,inbox,attempt}.sql | sql
FREQUENCY_DSN="root:$pw@tcp($(docker port "$db" 3306/tcp))/frequency_live?parseTime=true"
PAIR_VALKEY=$(docker port "$vk" 6379/tcp)
export FREQUENCY_DSN PAIR_VALKEY PAIR_PASSWORD="$pw"
export DSP_MARIADB_TEST_DSN="$FREQUENCY_DSN" DSP_VALKEY_TEST_ADDR="$PAIR_VALKEY" DSP_VALKEY_TEST_PASSWORD="$pw"
tags=frequencylive,frequencypair,budgetpair,targetinglive,loadpair
go test -p 1 -timeout 3m -tags "$tags" -count=1 -v -run 'LoadPair$' ./internal/dsp/control ./internal/dsp/frequency | tee "$out/run.log"
if grep -q -- '--- SKIP:' "$out/run.log"; then exit 1; fi
for test in Preview Admission Unknown; do grep -q "^--- PASS: Test${test}LoadPair " "$out/run.log"; done
echo PASS >"$out/status"
