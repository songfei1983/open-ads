#!/bin/sh
# Extract two locally built console images without starting their entrypoints.
set -eu
previous=${1:?supply previous console image}
candidate=${2:?supply candidate console image}
cd "$(dirname "$0")/.."
root=$(mktemp -d)
cid=
cleanup(){
  if [ -n "$cid" ]; then docker rm "$cid" >/dev/null; fi
  rm -rf -- "$root"
}
trap cleanup EXIT
extract(){
  mkdir "$root/$1"
  cid=$(docker create --network none "$2")
  docker cp "$cid:/console" "$root/$1/console"
  docker cp "$cid:/app/web" "$root/$1/web"
  docker rm "$cid" >/dev/null
  cid=
  docker image inspect --format '{{.Id}} {{.Size}}' "$2"
}
extract previous "$previous"
extract candidate "$candidate"
image=$(sed -n "s/^IMAGE = '\(.*\)'/\1/p" scripts/run-ui-tests.py)
docker run --rm --init --network none --cap-drop ALL --security-opt no-new-privileges --shm-size 512m \
  -v "$root:/images:ro" -v "$PWD:/work:ro" -w /work "$image" node scripts/compare-console.mjs
