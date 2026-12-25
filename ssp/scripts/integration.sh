#!/usr/bin/env bash
# SSP control-plane integration smoke. Requires a running SSP (with the
# management API configured) and MariaDB/Valkey. It exercises the publish
# pipeline, readiness gating, supply authentication and both ingress paths.
set -euo pipefail

BASE="${SSP_BASE_URL:-http://127.0.0.1:8080}"
ADMIN_TOKEN="${SSP_ADMIN_TOKEN:?SSP_ADMIN_TOKEN is required}"
SUPPLY_KEY="${SSP_SUPPLY_KEY:-supply-secret-value-0123456789}"
DSP_URL="${SSP_DSP_BID_URL:-http://127.0.0.1:8081/openrtb2/bid}"

auth=(-H "Authorization: Bearer $ADMIN_TOKEN" -H "Content-Type: application/json")
workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT

json_field() {
  python3 -c 'import json,sys; print(json.load(sys.stdin).get(sys.argv[1],""))' "$1"
}

# Populate SIGN_TIMESTAMP / SIGN_NONCE / SIGN_SIGNATURE for one Supply request.
# Recompute these for every request: replaying a nonce is rejected by the SSP.
sign_supply_request() {
  local method="$1" url="$2" body="$3" secret="$4"
  IFS=$'\t' read -r SIGN_TIMESTAMP SIGN_NONCE SIGN_SIGNATURE < <(
    python3 - "$method" "$url" "$body" "$secret" <<'PY'
import hashlib, hmac, secrets, sys, time
from urllib.parse import urlsplit

method, url, body, secret = sys.argv[1:]
target = urlsplit(url)
request_uri = target.path or "/"
if target.query:
    request_uri += "?" + target.query
timestamp = str(int(time.time()))
nonce = secrets.token_hex(16)
digest = hashlib.sha256(body.encode()).hexdigest()
canonical = "\n".join(("v1", timestamp, nonce, method.upper(), target.netloc.lower(), request_uri, digest))
signature = "v1=" + hmac.new(secret.encode(), canonical.encode(), hashlib.sha256).hexdigest()
print(timestamp, nonce, signature, sep="\t")
PY
  )
}

wait_for() {
  local url="$1" expected="$2" attempts="${3:-30}"
  for _ in $(seq 1 "$attempts"); do
    code="$(curl -s -o /dev/null -w '%{http_code}' "$url" || true)"
    if [ "$code" = "$expected" ]; then return 0; fi
    sleep 1
  done
  echo "timeout waiting for $url to return $expected" >&2
  return 1
}

create() {
  local resource="$1" body="$2"
  curl --fail --silent -X POST "$BASE/admin/v1/$resource" "${auth[@]}" -d "$body" | json_field id
}

publish() {
  local resource="$1" id="$2" version="${3:-1}"
  local code
  code="$(curl -s -o "$workdir/publish.json" -w '%{http_code}' -X POST \
    "$BASE/admin/v1/$resource/$id/publish" "${auth[@]}" -d "{\"version\":$version}")"
  if [ "$code" != "202" ]; then
    echo "publish $resource/$id failed: $code $(cat "$workdir/publish.json")" >&2
    return 1
  fi
}

echo "==> waiting for SSP health"
wait_for "$BASE/healthz" 200

echo "==> management API authentication"
test "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/admin/v1/publishers")" = "401"
test "$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $ADMIN_TOKEN" "$BASE/admin/v1/publishers")" = "200"

echo "==> creating and publishing the sandbox supply chain"
publisher="$(create publishers '{"name":"CI Publisher"}')"
property="$(create properties "{\"publisher_id\":\"$publisher\",\"name\":\"CI Site\",\"type\":\"site\",\"external_id\":\"publisher.test\"}")"
policy="$(create auction-policies '{"name":"CI first price"}')"
placement="$(create placements "{\"property_id\":\"$property\",\"auction_policy_id\":\"$policy\",\"name\":\"CI Leaderboard\",\"media_type\":\"banner\",\"width\":728,\"height\":90,\"floor_cpm_micros\":1200000,\"currency\":\"USD\",\"privacy_policy\":\"consent_required\",\"allowed_origins\":[\"https://publisher.test\"]}")"
supply="$(create supply-endpoints "{\"property_id\":\"$property\",\"name\":\"CI Supply\",\"protocol_version\":\"openrtb2.6\",\"credential\":\"$SUPPLY_KEY\",\"allowed_origins\":[\"https://publisher.test\"],\"rate_limit_per_second\":100}")"
dsp="$(create dsp-endpoints "{\"name\":\"CI DSP\",\"bid_url\":\"$DSP_URL\",\"openrtb_profile\":\"openrtb2.6\",\"callback_hosts\":[\"127.0.0.1\"],\"priority\":10,\"timeout_ms\":50}")"

publish publishers "$publisher"
publish properties "$property"
publish auction-policies "$policy"
publish placements "$placement"
publish supply-endpoints "$supply"
publish dsp-endpoints "$dsp"

echo "==> waiting for the published manifest"
sync_before=""
loaded=false
for _ in $(seq 1 30); do
  if [ -z "$sync_before" ]; then
    curl --fail --silent "$BASE/admin/v1/config-outbox?status=pending&limit=200" "${auth[@]}" > "$workdir/pending.json"
    curl --fail --silent "$BASE/admin/v1/config-outbox?status=failed&limit=200" "${auth[@]}" > "$workdir/failed.json"
    if python3 -c 'import json,sys; sys.exit(0 if all(json.load(open(p))==[] for p in sys.argv[1:]) else 1)' "$workdir/pending.json" "$workdir/failed.json"; then
      sync_before="$(curl --fail --silent "$BASE/metrics" | awk '$1 == "open_ads_ssp_config_syncs_total" {print $2}')"
      [[ "$sync_before" =~ ^[0-9]+$ ]] || { echo 'missing SSP successful refresh counter' >&2; exit 1; }
    fi
  fi
  # Resource versions and manifest batch versions are independent. Require a
  # successful refresh after delivery, so an earlier ready snapshot cannot pass.
  if [ -n "$sync_before" ]; then
    sync_after="$(curl --fail --silent "$BASE/metrics" | awk '$1 == "open_ads_ssp_config_syncs_total" {print $2}')"
    ready="$(curl --fail --silent "$BASE/readyz" || true)"
    if python3 -c 'import json,sys
try:
    body=json.load(sys.stdin)
    loaded=body.get("status")=="ready" and int(sys.argv[2])>int(sys.argv[1])
except (ValueError, TypeError):
    loaded=False
sys.exit(0 if loaded else 1)' "$sync_before" "$sync_after" <<< "$ready"; then
      loaded=true
      break
    fi
  fi
  sleep 1
done
[ "$loaded" = true ] || { echo 'timeout waiting for config outbox delivery and a subsequent ready refresh' >&2; exit 1; }
echo "$ready"

echo "==> supply ingress"
supply_body="{\"id\":\"ci-supply-1\",\"imp\":[{\"id\":\"1\",\"tagid\":\"$placement\",\"banner\":{\"w\":728,\"h\":90}}],\"site\":{\"domain\":\"publisher.test\",\"page\":\"https://publisher.test/demo\"},\"tmax\":120,\"cur\":[\"USD\"]}"
test "$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/openrtb2/auction" -H 'Content-Type: application/json' -H "X-Supply-Key: wrong-credential-0123456789" -d "$supply_body")" = "401"
sign_supply_request POST "$BASE/openrtb2/auction" "$supply_body" "$SUPPLY_KEY"
response="$(curl --fail --silent -X POST "$BASE/openrtb2/auction" -H 'Content-Type: application/json' \
  -H "X-Supply-Key: $SUPPLY_KEY" \
  -H "X-OpenAds-Timestamp: $SIGN_TIMESTAMP" \
  -H "X-OpenAds-Nonce: $SIGN_NONCE" \
  -H "X-OpenAds-Signature: $SIGN_SIGNATURE" -d "$supply_body")"
echo "$response"
echo "$response" | grep -q '"id":"ci-supply-1"'
echo "$response" | grep -q '"nbr":2'

echo "==> SDK ingress"
sdk_body="{\"placement_id\":\"$placement\",\"slot\":{\"id\":\"leaderboard\",\"width\":728,\"height\":90},\"page\":{\"origin\":\"https://publisher.test\",\"path\":\"/demo\"}}"
sdk="$(curl --fail --silent -X POST "$BASE/sdk/v1/ad-requests" -H 'Content-Type: application/json' -H 'Origin: https://publisher.test' -d "$sdk_body")"
echo "$sdk"
echo "$sdk" | grep -q '"status":"no_fill"'
test "$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/sdk/v1/ad-requests" -H 'Content-Type: application/json' -H 'Origin: https://evil.test' -d "$sdk_body")" = "403"

echo "==> SSP integration smoke passed"
