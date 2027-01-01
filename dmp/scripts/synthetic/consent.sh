#!/bin/sh
set -eu
export GOWORK=off
cd "$(dirname "$0")"
umask 077
profile=consentlive
if [ "${1:-}" = --frequency ];then profile=consentlive,frequencylive;fi
if [ "${1:-}" = --brand ];then profile=consentlive,qualitylive;fi
out=$(mktemp -d "${TMPDIR:-/tmp}/consent.XXXXXXXX")
echo "Evidence $out"
CONSENT_PASSWORD=$(openssl rand -hex 24)
export CONSENT_PASSWORD
SSP_PASSWORD=$(openssl rand -hex 24)
SSP_INBOX_BIN="$out/inbox"
export SSP_PASSWORD SSP_INBOX_BIN
unset SSP_SQL INBOX_SQL
DSP_PASSWORD=$(openssl rand -hex 24)
DSP_INBOX_BIN="$out/dsp"
export DSP_PASSWORD DSP_INBOX_BIN
ssp=../../../ssp
dsp_module=../../../dsp
# The media child receives no PATH. Keep its real bidder beside the test binary.
export MEASUREMENT_BIDDER="$out/bidder$(go env GOEXE)"
go -C "$dsp_module" build -race -tags measurementlive -o "$MEASUREMENT_BIDDER" ./measurementtest/cmd/bidder
test_ssp(){
 go -C "$ssp" test "$@"
}
dsp_pkg=./internal/dsp/adapter/http
go -C "$dsp_module" test -tags "$profile" -race -count=1 -covermode=atomic -coverprofile="$out/dsp-unit.out" "$dsp_pkg"
go -C "$dsp_module" test -tags "$profile" -race -covermode=atomic -cover -c -o "$DSP_INBOX_BIN" "$dsp_pkg"
MEDIA_BIN="$out/media"
export MEDIA_BIN
media=measurementlive
if [ "$profile" = consentlive,qualitylive ];then media=measurementlive,consentlive,qualitylive;fi
test_ssp -tags $media -race -count=1 -covermode=atomic -coverprofile="$out/media-unit.out" ./internal/ssp/adapter/http
test_ssp -tags $media,medialive -race -cover -covermode=atomic -c -o "$MEDIA_BIN" ./internal/ssp/adapter/http
ssp_pkg=./internal/ssp/dmp
test_ssp -tags consentlive -race -count=1 -covermode=atomic -coverprofile="$out/ssp-unit.out" "$ssp_pkg"
test_ssp -tags consentlive -race -covermode=atomic -cover -c -o "$SSP_INBOX_BIN" "$ssp_pkg"
sql=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=probe -e MARIADB_DATABASE=consent -e MARIADB_PASSWORD="$CONSENT_PASSWORD" mariadb:13.1)
cache=
inbox=
dsp=
supply=
budget=
supply_sql(){
 docker exec -i "$supply" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -uprobe frequency_supply'
}
cleanup(){
 if [ -n "$budget" ];then docker stop "$budget" >/dev/null;fi
 if [ -n "$supply" ];then docker stop "$supply" >/dev/null;fi
 if [ -n "$dsp" ];then docker stop "$dsp" >/dev/null;fi
 if [ -n "$inbox" ];then docker stop "$inbox" >/dev/null;fi
 if [ -n "$cache" ];then docker stop "$cache" >/dev/null;fi
 docker stop "$sql" >/dev/null
}
trap cleanup EXIT
inbox=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=inbox -e MARIADB_DATABASE=inbox -e MARIADB_PASSWORD="$SSP_PASSWORD" mariadb:13.1)
dsp=$(docker run --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_USER=inbox -e MARIADB_DATABASE=inbox -e MARIADB_PASSWORD="$DSP_PASSWORD" mariadb:13.1)
dsp_sql(){
 docker exec -i "$dsp" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -uinbox inbox'
}
inbox_sql(){
 docker exec -i "$inbox" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -N -uinbox inbox'
}
cache=$(docker run --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$CONSENT_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
ready(){
 n=0
 until docker exec "$dsp" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$inbox" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$sql" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1 && docker exec "$cache" valkey-cli ping | grep -q PONG; do
   n=$((n+1)); [ "$n" -lt 60 ] || exit 1
   sleep 1
 done
 CONSENT_SQL=$(docker port "$sql" 3306/tcp)
 CONSENT_CACHE=$(docker port "$cache" 6379/tcp)
 SSP_SQL=$(docker port "$inbox" 3306/tcp)
 DSP_SQL=$(docker port "$dsp" 3306/tcp)
 export DSP_SQL SSP_SQL CONSENT_SQL CONSENT_CACHE
}
run(){
 if ! go test -tags "$profile" -race -count=1 -v -covermode=atomic -coverprofile="$out/$1.out" -run "$2" ../../internal/dmp/application/consent >"$out/$1.log" 2>&1;then
  tail -25 "$out/$1.log";exit 1
 fi
 if grep -Eq '127[.]0[.]0[.]1|synthetic-sports|subject_ref|[Ss]ignature|[Cc]onsentRevision|[[:xdigit:]]{64}' "$out/$1.log";then
   echo "sensitive data in synthetic logs" >&2; exit 1
 fi
 cat "$out/$1.log"
 if grep -q -- '--- SKIP:' "$out/$1.log";then exit 1;fi
}
ready
docker exec -i "$sql" sh -c 'MYSQL_PWD="$MARIADB_PASSWORD" mariadb -uprobe consent' <consent.sql
echo 'CREATE TABLE disclosure_receipt(ticket BINARY(64) PRIMARY KEY) ENGINE=InnoDB' | dsp_sql
echo 'CREATE TABLE lookup_receipt(ticket BINARY(64) PRIMARY KEY,matched BOOLEAN NOT NULL CHECK(matched=1)) ENGINE=InnoDB' | inbox_sql
if [ "$profile" = consentlive,qualitylive ];then
 echo "CREATE TABLE brand_receipt(ticket BINARY(64) PRIMARY KEY,outcome VARBINARY(8) NOT NULL CHECK(outcome IN ('allow','review','block'))) ENGINE=InnoDB" | dsp_sql
 export BRAND_FIXTURE_END=$(( $(date +%s) + 300 ))
 run brand '^TestBrand(Grant|Binding|Delivery|Revoked|Expired|Drop|Untrusted|Media|Uncertain)$'
 test "$(echo "SELECT COUNT(*) FROM brand_receipt" | dsp_sql)" = 4
 test "$(echo "SELECT COUNT(*) FROM brand_receipt WHERE outcome='review'" | dsp_sql)" = 4
 for name in Grant Binding Delivery Revoked Expired Drop Untrusted Media Uncertain; do grep -q "^--- PASS: TestBrand$name (" "$out/brand.log" || exit 1;done
fi
if [ "${1:-}" = --frequency ];then
 export FREQUENCY_SSP_BIN="$out/issuer$(go env GOEXE)"
 test_ssp -tags frequencylive -race -c -o "$FREQUENCY_SSP_BIN" ./internal/ssp/render
 supply_pw=$(openssl rand -hex 24)
 supply=$(docker run --pull never --rm -d -p 127.0.0.1::3306 -e MARIADB_RANDOM_ROOT_PASSWORD=1 -e MARIADB_DATABASE=frequency_supply -e MARIADB_USER=probe -e MARIADB_PASSWORD="$supply_pw" mariadb:13.1)
 n=0
 until docker exec "$supply" healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1;do
  n=$((n+1)); [ "$n" -lt 60 ] || exit 1
  sleep 1
 done
 for migration in "$ssp"/migrations/*.up.sql;do supply_sql <"$migration";done
 supply_sql <"$ssp/internal/ssp/ledger/testdata/frequency.sql"
 export SSP_MARIADB_TEST_DSN="probe:$supply_pw@tcp($(docker port "$supply" 3306/tcp))/frequency_supply?parseTime=true"
 PAIR_PASSWORD=$(openssl rand -hex 24)
 budget=$(docker run --pull never --rm -d -p 127.0.0.1::6379 -e VALKEYCLI_AUTH="$PAIR_PASSWORD" valkey/valkey:9.2-alpine sh -c 'exec valkey-server --save "" --appendonly no --requirepass "$VALKEYCLI_AUTH"')
 PAIR_VALKEY=$(docker port "$budget" 6379/tcp)
 export PAIR_PASSWORD PAIR_VALKEY
 export FREQUENCY_PLAN_BIN="$out/plan$(go env GOEXE)"
 bridge=consentlive,frequencylive,frequencybridge,budgetpair
 if [ -n "${PAIR_TARGET:-}" ]; then
  case "$PAIR_TARGET" in scan|index) bridge="$bridge,targetinglive,loadpair";; *) exit 2;; esac
  dsp_sql <<'SQL'
CREATE TABLE synthetic_preview_approval (tenant BINARY(16), line_id BINARY(16), generation BIGINT UNSIGNED, digest BINARY(32) NOT NULL,
 withdrawn BOOLEAN NOT NULL DEFAULT FALSE, PRIMARY KEY(tenant,line_id,generation)) ENGINE=InnoDB;
CREATE TABLE synthetic_preview_rollout (tenant BINARY(16), manifest_clock BIGINT UNSIGNED, edition BINARY(32) NOT NULL,
 capability VARBINARY(48) NOT NULL, paused BOOLEAN NOT NULL, PRIMARY KEY(tenant,manifest_clock)) ENGINE=InnoDB;
SQL
 fi
 go -C "$dsp_module" test -race -covermode=atomic -coverpkg=github.com/songfei1983/open-ads/ssp/synthetic,./internal/dsp/control,./internal/dsp/targeting,./internal/dsp/lease,./internal/dsp/decision,./internal/dsp/adapter/http,./internal/dsp/frequency,github.com/songfei1983/open-ads/ssp/internal/ssp/auction,github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http -tags "$bridge" -c -o "$FREQUENCY_PLAN_BIN" ./internal/dsp/frequency
 dsp_sql <"$dsp_module/internal/dsp/frequency/testdata/frequency.sql"
 dsp_sql <"$dsp_module/internal/dsp/frequency/testdata/inbox.sql"
 dsp_sql <"$dsp_module/internal/dsp/frequency/testdata/attempt.sql"
 for f in "$dsp_module"/migrations/*.up.sql;do dsp_sql <"$f";done
 dsp_sql <"$dsp_module/internal/dsp/frequency/testdata/reconcile.sql"
 run binding '^TestFrequency(Grant|Fence|Pending|Invalid|Delivery|Lost|Closed|Paired|Refused|Withdrawn|Multi|MultiConflict|MultiRace|MultiFence|MultiDrain|MultiAck|CloseConflict|PairLost|PairPending|PairBound|PairRace|Twenty)$'
 for name in Grant Fence Pending Invalid Delivery Lost Closed Paired Refused Withdrawn Multi MultiConflict MultiRace MultiFence MultiDrain MultiAck CloseConflict PairLost PairPending PairBound PairRace Twenty;do grep -q "^--- PASS: TestFrequency$name (" "$out/binding.log";done
 for pkg in decision adapter/http; do
  awk -v path="/$pkg/frequency_bridge.go:" 'NF==3 && index($1,path){n+=$2;if($3>0)h+=$2} END{print path,h "/" n;if(!n||100*h<85*n)exit 1}' "$out/issue-reserve.out"
 done
 awk 'NF==3 && /consent\/frequency_ack.go:/{n+=$2;if($3>0)h+=$2} END{print "frequency ack",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/binding.out"
 awk 'NF==3 && /consent\/frequency_grant.go:/{n+=$2;if($3>0)h+=$2} END{print "frequency grant",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/binding.out"
 awk 'NF==3 && /consent\/frequency.go:/{n+=$2;if($3>0)h+=$2} END{print "frequency",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/binding.out"
fi
run before '^(TestCheckpointScopeDigest|TestWithdrawalHandoffLock|TestStoredOrderBinding|TestStoredWithdrawalBinding|TestDSPUncertain|TestPurposeSplit|TestMediaNoDisclosure|TestMediaLookup|TestLookupSend|TestLookupExit|TestLookupFence|TestHandoffFaults|TestDelivery|TestLostReceipt|TestHandoffOrder|TestHandoffInvalid|TestConsentLive|TestConsentFailures|TestDenyOutage)$'
receipts=$(echo 'SELECT COUNT(*) FROM lookup_receipt' | inbox_sql)
echo "independent SSP receipts $receipts"
test "$receipts" = 6
disclosures=$(echo 'SELECT COUNT(*) FROM disclosure_receipt' | dsp_sql)
echo "independent DSP disclosures $disclosures"
test "$disclosures" = 2
docker restart "$sql" "$cache" "$inbox" "$dsp" >/dev/null
ready
if [ "$profile" = consentlive,qualitylive ];then
 run brand-recovery '^TestBrandRecovery$'
 grep -q '^--- PASS: TestBrandRecovery (' "$out/brand-recovery.log"
 test -s "$out/dsp-TestBrandRecovery.out"
 test "$(echo "SELECT COUNT(*) FROM brand_receipt" | dsp_sql)" = 4
 test "$(echo "SELECT COUNT(*) FROM brand_receipt WHERE outcome='review'" | dsp_sql)" = 4
fi
if [ "$profile" = consentlive,frequencylive ];then
 batch=04000000000000000000000000000000
 test "$(echo "SELECT COUNT(*) FROM fc_gate WHERE tenant_id=UNHEX('$batch')" | supply_sql)" = 3 || { echo "missing auction registrations";exit 1; }
 echo "3 SSP frequency registrations"
 test "$(echo "SELECT COUNT(*) FROM fc_issue x JOIN fc_attempt a USING(tenant,opportunity,bid,reservation,ticket,receipt) WHERE x.tenant=UNHEX('$batch') AND a.phase='ready'" | dsp_sql)" = 3 || { echo "missing issue fence";exit 1; }
 test "$(echo "SELECT COUNT(DISTINCT reservation) FROM fc_prepared WHERE tenant=UNHEX('$batch') AND risk=7" | dsp_sql)" = 20 || { echo "missing 20 independent budget plans"; exit 1; }
 test "$(echo 'SELECT COUNT(*) FROM frequency_inbox WHERE closed=1' | dsp_sql)" = 32
 test "$(echo 'SELECT COUNT(*) FROM frequency_inbox WHERE received=1' | dsp_sql)" = 28
 test "$(echo 'SELECT COUNT(*) FROM frequency_inbox WHERE received=1 AND closed=0' | dsp_sql)" = 1
 test "$(echo 'SELECT COUNT(*) FROM fc_hold' | dsp_sql)" = 7
 test "$(echo "SELECT COUNT(DISTINCT ticket) FROM frequency_inbox WHERE tenant='$batch' AND closed AND received" | dsp_sql)" = 20
 test "$(echo "SELECT COUNT(*) FROM frequency_inbox i JOIN fc_hold h ON h.tenant=UNHEX(i.tenant) AND h.receipt=i.hold_digest WHERE i.tenant='$batch' AND i.consumed AND h.phase='committed'" | dsp_sql)" = 3
 test "$(echo "SELECT COUNT(*) FROM frequency_inbox WHERE tenant='$batch' AND consumed=1" | dsp_sql)" = 20
 test "$(echo "SELECT COUNT(*) FROM fc_attempt WHERE tenant=UNHEX('$batch') AND phase='ready'" | dsp_sql)" = 3
 test "$(echo "SELECT COUNT(*) FROM fc_return_checkpoint c JOIN fc_attempt a USING(tenant,reservation,seal)
 JOIN fc_prepared p USING(tenant,opportunity,reservation,hold_digest,risk)
 JOIN budget_lease d ON d.tenant_id=p.tenant AND d.line_item_id=p.line_id AND d.lease_id=c.daily AND d.budget_scope='daily'
 JOIN budget_lease l ON l.tenant_id=p.tenant AND l.line_item_id=p.line_id AND l.lease_id=c.lifetime AND l.budget_scope='lifetime'
 WHERE c.tenant=UNHEX('$batch') AND c.generation=8 AND a.phase='sealed'" | dsp_sql)" = 17
 delivered=3
 if [ "${PAIR_DROP:-}" = reservation ];then
  delivered=2
  test "$(echo "SELECT COUNT(*) FROM ssp_billable_outbox WHERE tenant_id=UNHEX('$batch') AND published_at IS NULL AND status='pending' AND last_http_status=500 AND attempt_count=4" | supply_sql)" = 1
  echo "One missing runtime reservation remains pending after two signed retries"
 fi
 test "$(echo "SELECT COUNT(*) FROM ssp_billable_outbox WHERE tenant_id=UNHEX('$batch') AND published_at IS NOT NULL AND last_http_status=204" | supply_sql)" = "$delivered"
 test "$(echo "SELECT COUNT(*) FROM fc_terminal_evidence WHERE tenant=UNHEX('$batch') AND spent=0" | dsp_sql)" = 17
 test "$(echo "SELECT COUNT(*) FROM fc_terminal_evidence WHERE tenant=UNHEX('$batch') AND spent=7" | dsp_sql)" = "$delivered"
 if [ "${PAIR_RETIRE:-}" = 1 ];then
  test "$(echo "SELECT COUNT(*) FROM fc_retired r JOIN fc_worker_stop w USING(tenant,reservation)
 JOIN fc_terminal_evidence t USING(tenant,reservation,daily,lifetime,terminal)
 JOIN budget_lease d ON d.tenant_id=t.tenant AND d.lease_id=t.daily JOIN budget_lease l ON l.tenant_id=t.tenant AND l.lease_id=t.lifetime
 WHERE r.tenant=UNHEX('$batch') AND w.run_id=t.runtime_run AND r.observed_at=t.not_before
 AND t.not_before=GREATEST(d.settlement_grace_until,l.settlement_grace_until)
 AND d.budget_scope='daily' AND l.budget_scope='lifetime' AND d.status='expired' AND l.status='expired'
 AND d.held_micros=0 AND l.held_micros=0 AND r.released=100-t.spent AND (w.source_event IS NULL)=(t.spent=0)" | dsp_sql)" = "$((17+delivered))"
  test "$(echo "SELECT COUNT(*) FROM budget_lease l JOIN budget_account a USING(tenant_id,line_item_id,budget_scope,period_start)
 WHERE tenant_id=UNHEX('$batch') AND l.status='expired' AND a.leased_micros=0 AND a.spent_micros IN (0,7)" | dsp_sql)" = "$((2*(17+delivered)))"
  test "$(echo "SELECT COUNT(*) FROM budget_lease l JOIN budget_account a USING(tenant_id,line_item_id,budget_scope,period_start)
 WHERE tenant_id=UNHEX('$batch') AND l.status='active' AND l.held_micros=93 AND a.leased_micros=93 AND a.spent_micros=7" | dsp_sql)" = "$((2*(3-delivered)))"
  test "$(echo "SELECT SUM(released) FROM fc_retired WHERE tenant=UNHEX('$batch')" | dsp_sql)" = "$((1700+93*delivered))"
  test "$(echo "SELECT COUNT(*) FROM fc_worker_stop WHERE tenant=UNHEX('$batch')" | dsp_sql)" = "$((17+delivered))"
 awk 'NF==3 && /lease\/retire_live.go:/{n+=$2;if($3>0)h+=$2} END{print "retirement",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/issue-retire.out"
  echo "retired $((17+delivered)) pairs, $((1700+93*delivered)) unused per scope, $((3-delivered)) pairs pinned"
 else
 test "$(echo "SELECT COUNT(*) FROM budget_lease l JOIN budget_account a USING(tenant_id,line_item_id,budget_scope,period_start)
 WHERE tenant_id=UNHEX('$batch') AND l.held_micros=100 AND a.leased_micros=100 AND a.spent_micros=0" | dsp_sql)" = 34
 test "$(echo "SELECT COUNT(*) FROM budget_lease l JOIN budget_account a USING(tenant_id,line_item_id,budget_scope,period_start)
 WHERE tenant_id=UNHEX('$batch') AND l.held_micros=93 AND a.leased_micros=93 AND a.spent_micros=7" | dsp_sql)" = 6
 test "$(echo "SELECT COUNT(*) FROM fc_terminal_evidence t JOIN budget_lease d ON d.tenant_id=t.tenant AND d.lease_id=t.daily JOIN budget_lease l ON l.tenant_id=t.tenant AND l.lease_id=t.lifetime
 WHERE t.tenant=UNHEX('$batch') AND d.status='active' AND l.status='active' AND d.budget_scope='daily' AND l.budget_scope='lifetime'
 AND d.held_micros=100-t.spent AND l.held_micros=100-t.spent AND t.not_before=GREATEST(d.settlement_grace_until,l.settlement_grace_until)" | dsp_sql)" = "$((17+delivered))"
 echo "40 leases pinned"
 fi
 awk 'NF==3 && /lease\/terminal_live.go:/{n+=$2;if($3>0)h+=$2} END{print "terminal evidence",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/issue-billing.out"
 echo "17 sealed and $delivered billed runtime checkpoints"
 echo "restarted DSP: 20 consumed, 3 committed frequency holds, 3 ready, 17 sealed checkpoints"
 test "$(echo "SELECT COUNT(*) FROM fc_hold h JOIN frequency_inbox i ON i.tenant=LOWER(HEX(h.tenant)) AND i.hold_digest=h.receipt WHERE i.closed=1 AND i.consumed=1 AND h.phase='committed'" | dsp_sql)" = 4
 for tbl in ssp_delivery_event publisher_payable_ledger ssp_billable_outbox fc_acceptance;do
  test "$(echo "SELECT COUNT(*) FROM $tbl" | supply_sql)" = 4
 done
 test "$(echo 'SELECT COUNT(*) FROM fc_attempt' | dsp_sql)" = 22
 test "$(echo "SELECT COUNT(*) FROM fc_attempt a JOIN fc_prepared p USING(tenant,opportunity,reservation,hold_digest,risk) JOIN fc_hold h ON h.tenant=a.tenant AND h.opportunity=a.opportunity AND h.receipt=a.hold_digest AND h.bid=a.bid AND h.imp=a.imp AND h.auction=a.auction JOIN frequency_inbox i ON i.ticket=LOWER(HEX(a.ticket)) AND i.tenant=LOWER(HEX(a.tenant)) AND i.hold_digest=a.hold_digest WHERE i.closed=1 AND i.consumed=1 AND a.phase='ready' AND a.receipt IS NOT NULL AND a.risk=7" | dsp_sql)" = 4
 echo "four prebound budget attempts matched closed tickets and holds"
 test "$(echo 'SELECT COUNT(*) FROM fc_return_intent' | dsp_sql)" = 18
 test "$(echo 'SELECT COUNT(*) FROM fc_return_checkpoint' | dsp_sql)" = 18
 test "$(echo "SELECT COUNT(*) FROM fc_return_checkpoint c JOIN fc_return_intent z USING(reservation,seal)
 JOIN fc_attempt a USING(tenant,reservation,seal)
 JOIN fc_prepared p USING(tenant,opportunity,reservation,hold_digest,risk)
 JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket)) AND i.hold_digest=a.hold_digest
 WHERE a.phase='sealed' AND a.receipt IS NOT NULL AND a.risk=7 AND i.received AND i.closed AND i.consumed
 AND NOT EXISTS(SELECT 1 FROM fc_hold h WHERE h.tenant=a.tenant AND h.opportunity=a.opportunity)" | dsp_sql)" = 18
 test "$(echo 'SELECT COUNT(*) FROM budget_reservation_settlement' | dsp_sql)" = 6
 test "$(echo "SELECT SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=UNHEX('$batch')" | dsp_sql)" = 21
 test "$(echo 'SELECT COUNT(*) FROM fc_charge_gate' | dsp_sql)" = 0
 paid=$(echo "SELECT HEX(event_id),HEX(source_event_key),auction_id,bid_id,imp_id,amount_micros FROM ssp_billable_outbox WHERE tenant_id=UNHEX('$batch') AND status IN ('delivered','pending') ORDER BY event_id" | supply_sql)
 booked=$(echo "SELECT HEX(e.event_id),HEX(e.source_event_key),e.auction_id,e.bid_id,e.imp_id,l.amount_micros FROM dsp_delivery_event e JOIN advertiser_spend_ledger l ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id JOIN fc_fact f ON f.tenant=e.tenant_id AND f.event_id=e.event_id WHERE e.tenant_id=UNHEX('$batch') AND ABS(UNIX_TIMESTAMP(e.occurred_at)*1000000000-f.fact_at)<1000 ORDER BY e.event_id" | dsp_sql)
 test -n "$paid" && test "$paid" = "$booked" || exit 1
 awk 'NF==3 && /lease\/charge_live.go:/{n+=$2;if($3>0)h+=$2} END{print "charge",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/issue-billing.out"
 echo "18 authenticated refusal checkpoints, 6 scope receipts, 3 distinct billable events, 21 micros"
 test "$(echo 'SELECT COUNT(*) FROM fc_fact' | dsp_sql)" = 4
 accepted=$(echo 'SELECT HEX(tenant_id),HEX(hold_ref),HEX(opportunity),HEX(event_id),accepted_ns FROM fc_acceptance ORDER BY tenant_id,opportunity' | supply_sql)
 committed=$(echo "SELECT HEX(h.tenant),HEX(h.receipt),HEX(h.opportunity),HEX(f.event_id),f.fact_at FROM fc_fact f JOIN fc_hold h USING(tenant,opportunity) WHERE f.kind='accepted' ORDER BY h.tenant,h.opportunity" | dsp_sql)
 test -n "$accepted" && test "$accepted" = "$committed" || exit 1
 echo 'SSP/DSP historical acceptance matched four exact events'
 awk 'NF==3 && /frequency_inbox.go:/{n[$1]=$2;if($3>0)h[$1]=$2} END{for(i in n){a+=n[i];b+=h[i]} print "frequency inbox",b "/" a;if(!a||100*b<85*a)exit 1}' "$out"/dsp-*.out
 run binding-recovery '^TestFrequencyRestart$'
 grep -q '^--- PASS: TestFrequencyRestart (' "$out/binding-recovery.log"
fi
run after '^(TestDSPRecovery|TestLookupRecovery|TestConsentRestart|TestReceiptRestart)$'
receipts=$(echo 'SELECT COUNT(*) FROM lookup_receipt' | inbox_sql)
echo "independent SSP receipts $receipts"
test "$receipts" = 6
disclosures=$(echo 'SELECT COUNT(*) FROM disclosure_receipt' | dsp_sql)
echo "independent DSP disclosures $disclosures"
test "$disclosures" = 2
for name in TestCheckpointScopeDigest TestWithdrawalHandoffLock TestStoredOrderBinding TestStoredWithdrawalBinding TestDSPUncertain TestPurposeSplit TestMediaNoDisclosure TestMediaLookup TestLookupSend TestLookupExit TestLookupFence TestLookupRecovery TestHandoffFaults TestDelivery TestLostReceipt TestReceiptRestart TestHandoffOrder TestHandoffInvalid TestConsentLive TestConsentFailures TestDenyOutage TestConsentRestart TestDSPRecovery;do
 test "$(grep -hFc -- "--- PASS: $name (" "$out"/*.log | awk '{n+=$1} END{print n}')" = 1
done
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "consent live",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out/after.out" "$out"/b*.out

for name in TestDSPUncertain TestPurposeSplit TestMediaNoDisclosure TestMediaLookup TestLookupSend TestLookupExit TestLookupFence TestLookupRecovery; do test -s "$out/ssp-$name.out";done
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "SSP inbox",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/ssp-*.out

test -s "$out/media-TestDSPUncertain.out"
test -s "$out/media-TestMediaLookup.out"
test -s "$out/media-TestMediaNoDisclosure.out"
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "SSP media",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/media-*.out

test -s "$out/dsp-TestDSPUncertain.out"
test -s "$out/dsp-TestDSPRecovery.out"
test -s "$out/dsp-TestMediaLookup.out"
test -s "$out/dsp-TestMediaNoDisclosure.out"
awk 'NF==3 && $1!="mode:" {sizes[$1]=$2;if($3>0)hits[$1]=$2}
 END{for(i in sizes){n+=sizes[i];hit+=hits[i]}print "DSP receiver",hit "/" n;if (!n||100*hit<85*n) exit 1}' "$out"/dsp-*.out

if [ "$profile" = consentlive,qualitylive ];then
 test -s "$out/media-TestBrandMedia.out"
 for name in Delivery Revoked Expired Drop Untrusted Media Uncertain;do test -s "$out/dsp-TestBrand$name.out";done
 for path in 'brand.go' 'brand_inbox.go';do
  awk -v file="/$path:" 'NF==3 && index($1,file){size[$1]=$2;if($3>0)hits[$1]=$2}
   END{for(i in size){n+=size[i];h+=hits[i]}print file,h "/" n;if(!n||100*h<85*n)exit 1}' "$out/brand.out" "$out"/dsp-*.out
 done
fi
