//go:build projectionlive && financeprojection

// Package watermark checks isolated synthetic USD v1 projection snapshots.
// It does not issue event-time seals or grant report access.
package watermark

import (
	"context"
	"database/sql"
	"regexp"
	"time"
)

type State string

const (
	Pending   State = "pending"
	Unknown   State = "unknown"
	Confirmed State = "confirmed"
	Ready     State = "ready"
)

type Cut struct {
	Tenant         string
	Supply, Demand uint64
}

// Both trusted event-time seals must cover AsOf for this exact snapshot.
// They cannot be inferred from event or acknowledgement timestamps.
type Window struct {
	Cut                                       Cut
	Click, AsOf, SupplyThrough, DemandThrough time.Time
}

var tenantID = regexp.MustCompile("^[0-9a-f]{32}$")

func (w Window) Check(current Cut, authorized bool) State {
	if !authorized || !tenantID.MatchString(w.Cut.Tenant) || w.Click.IsZero() || w.Click.Location() != time.UTC || w.AsOf.Location() != time.UTC {
		return Unknown
	}
	if w.Cut != current || current.Supply == 0 || current.Demand == 0 || w.AsOf.Before(w.Click.Add(7*24*time.Hour)) || w.SupplyThrough.Before(w.AsOf) || w.DemandThrough.Before(w.AsOf) {
		return Pending
	}
	return Ready
}

type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Read checks a common point in the monotonic source streams by bracketing
// the DSP read with two SSP reads. Never use replicas or independently stale
// snapshots. The caller must pin downstream reads to this cut.
func Read(ctx context.Context, supply, demand Reader, tenant string) (Cut, State) {
	if !tenantID.MatchString(tenant) || supply == nil || demand == nil {
		return Cut{}, Unknown
	}
	s := prefix(ctx, supply, tenant, "ssp")
	d := prefix(ctx, demand, tenant, "dsp")
	if s == 0 || d == 0 || prefix(ctx, supply, tenant, "ssp") != s || ctx.Err() != nil {
		return Cut{}, Pending
	}
	return Cut{tenant, s, d}, Confirmed
}

// The scoped PK makes seq distinct. Count plus both endpoints proves 1..tail.
// An empty stream has no explicit completeness evidence.
func prefix(ctx context.Context, db Reader, tenant, source string) uint64 {
	var tail uint64
	err := db.QueryRowContext(ctx, `SELECT s.tail FROM synthetic_stream s
 JOIN synthetic_event_outbox o USING(tenant_id)
 WHERE s.tenant_id=UNHEX(?) AND s.ack=s.tail AND s.tail>0
 GROUP BY s.tenant_id,s.tail
 HAVING COUNT(*)=s.tail AND MIN(o.seq)=1 AND MAX(o.seq)=s.tail
 AND COUNT(CASE WHEN o.state='acked' AND o.digest=UNHEX(SHA2(o.payload,256))
 AND BINARY JSON_EXTRACT(o.payload,'$.schema_version')='1'
 AND BINARY JSON_EXTRACT(o.payload,'$.synthetic')='true'
 AND BINARY JSON_EXTRACT(o.payload,'$.source')=JSON_QUOTE(?)
 AND BINARY JSON_EXTRACT(o.payload,'$.tenant')=JSON_QUOTE(?)
 AND CASE WHEN BINARY JSON_EXTRACT(o.payload,'$.event_type')='"click"' THEN
     BINARY JSON_EXTRACT(o.payload,'$.source')='"ssp"' AND JSON_CONTAINS_PATH(o.payload,'one','$.currency','$.amount_micros')=0
     ELSE BINARY JSON_EXTRACT(o.payload,'$.currency')='"USD"' END
 AND BINARY JSON_EXTRACT(o.payload,'$.event_id')=JSON_QUOTE(LOWER(HEX(o.event_id)))
 THEN 1 END)=s.tail`, tenant, source, tenant).Scan(&tail)
	if err != nil {
		return 0
	}
	return tail
}
