#!/bin/sh
set -eu
cd "$(dirname "$0")"
. ../../../identity/rbac/synthetic-db.sh
for file in ../../migrations/*.up.sql; do apply_sql "$supply" "$file"; done
apply_sql "$iam" ../../../identity/rbac/ticket.sql
apply_sql "$supply" ticket.sql
out=${1:?supply a temporary coverage directory}
go test -tags 'inventorylive qualitylive consentlive' -race -count=1 -covermode=atomic -coverprofile="$out/unit.out" ../../internal/ssp/quality
unset OA_TICKET_CHILD
if ! go test -tags 'inventorylive qualitylive consentlive' -race -count=1 -v -covermode=atomic \
 -coverpkg=github.com/songfei1983/open-ads/ssp/internal/ssp/quality -coverprofile="$out/store.out" \
 -run '^TestTicket(Supply|Concurrent|WriteFirst|RevokeFirst|ReceiptMatrix|LostResponse|HTTP|HTTPRecovery|Source|Commit)$' ../../internal/ssp/control >"$out/ticket.log" 2>&1; then
 cat "$out/ticket.log"
 exit 1
fi
cat "$out/ticket.log"
for name in Supply Concurrent WriteFirst RevokeFirst ReceiptMatrix LostResponse HTTP HTTPRecovery Source Commit; do
 grep -q "^--- PASS: TestTicket$name (" "$out/ticket.log" || exit 1
done
if grep -q -- '--- SKIP:' "$out/ticket.log"; then exit 1; fi
awk 'NF==3 && /\/quality\/ticket_live.go:/{n+=$2;if($3>0)h+=$2} END{print "ticket store",h "/" n;if(!n||h*100<n*85)exit 1}' "$out/store.out"
awk 'NF==3 && /\/ssp\/internal\/ssp\/quality\//{
 if (($1 in size) && size[$1]!=$2)exit 1
 size[$1]=$2;if($3>0)hit[$1]=$2
}END{for(i in size){n+=size[i];h+=hit[i]}print "quality combined",h "/" n;if(!n||100*h<85*n)exit 1}' "$out/unit.out" "$out/store.out"
awk 'NF==3 && /\/quality\/ticket_http.go:/{n+=$2;if($3>0)h+=$2} END{print "ticket HTTP",h "/" n;if(!n||h*100<n*85)exit 1}' "$out/store.out"
awk 'NF==3 && /\/quality\/ticket_source.go:/{n+=$2;if($3>0)h+=$2} END{print "ticket source",h "/" n;if(!n||h*100<n*85)exit 1}' "$out/store.out"
