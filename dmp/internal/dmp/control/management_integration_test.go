//go:build integration

package control_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
)

func TestManagementTenantVersions(t *testing.T) {
	a, b := newIntegrationStore(t), newIntegrationStore(t)
	const provider = `{"id":"source","namespace":"publisher-account-v1","display_name":"Source","license_version":"v1"}`
	const segment = `{"id":"sports","provider_id":"source","name":"Sports"}`
	first, _ := newTestServer(t, a)
	second, _ := newTestServer(t, b)
	createNamespace(t, first)
	if status, p := call(t, second, "POST", "/admin/v1/providers", provider); status != 422 {
		t.Fatalf("foreign namespace: %d %v", status, p)
	}
	createNamespace(t, second)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "segments", segment, 422},
		{"POST", "providers", provider, 201}, {"POST", "providers", provider, 409},
		{"POST", "segments", segment, 201}, {"POST", "segments", segment, 409},
		{"PUT", "providers/missing", `{"version":1,"namespace":"publisher-account-v1","display_name":"New","license_version":"v2"}`, 404},
		{"PUT", "segments/missing", `{"version":1,"provider_id":"source","name":"New"}`, 404},
		{"PUT", "segments/sports", `{"version":1,"provider_id":"other","name":"New"}`, 422},
	} {
		if status, p := call(t, first, tc.method, "/admin/v1/"+tc.path, tc.body); status != tc.want {
			t.Fatalf("%s: %d %v", tc.path, status, p)
		}
	}
	for _, tc := range []struct{ path, id, create, update string }{
		{"providers", "source", provider, `{"version":1,"namespace":"publisher-account-v1","display_name":"New","license_version":"v2"}`},
		{"segments", "sports", segment, `{"version":1,"provider_id":"source","name":"New"}`},
	} {
		if status, p := call(t, second, "POST", "/admin/v1/"+tc.path, tc.create); status != 201 {
			t.Fatalf("second tenant: %d %v", status, p)
		}
		id := tc.id
		for _, want := range []int{200, 409} {
			if status, p := call(t, first, "PUT", "/admin/v1/"+tc.path+"/"+id, tc.update); status != want {
				t.Fatalf("%s update: %d %v", id, status, p)
			}
		}
	}
	checkTenantState(t, a, 2, "New", "New", 2)
	checkTenantState(t, b, 1, "Source", "Sports", 0)
}

func checkTenantState(t *testing.T, s *control.ClickHouseStore, version uint64, display, name string, conflicts int) {
	t.Helper()
	ps, err := s.ListProviders(t.Context())
	if err != nil || len(ps) != 1 || ps[0].Version != version || ps[0].DisplayName != display {
		t.Fatalf("providers: %+v %v", ps, err)
	}
	ss, err := s.ListSegments(t.Context())
	if err != nil || len(ss) != 1 || ss[0].Version != version || ss[0].Name != name || ss[0].ProviderID != "source" {
		t.Fatalf("segments: %+v %v", ss, err)
	}
	entries, err := s.ListAudit(t.Context(), control.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	for _, e := range entries {
		if e.Action == control.ActionUpdate && e.Outcome == control.OutcomeConflict {
			got++
		}
	}
	if got != conflicts {
		t.Fatalf("stale updates: %d, want %d", got, conflicts)
	}
}

// Interrupt a single synchronous mutation before intent, definition or outcome.
// All preceding batches and reads use the real server.
type interruptedWrite struct {
	clickhouse.Conn
	remaining int
}

func (c *interruptedWrite) PrepareBatch(ctx context.Context, q string, opts ...driver.PrepareBatchOption) (driver.Batch, error) {
	c.remaining--
	if c.remaining == 0 {
		return nil, errors.New("interrupted write")
	}
	return c.Conn.PrepareBatch(ctx, q, opts...)
}

func TestManagementInterruptedUpdate(t *testing.T) {
	for _, stage := range []int{1, 2, 3} {
		s := newIntegrationStore(t)
		ctx := t.Context()
		input := control.NamespaceInput{ID: "account", DisplayName: "Before", HashingAlgorithm: control.HashingAlgorithmHMACSHA256, SubjectKeyVersion: 1, RetentionMonths: 2}
		meta := control.Mutation{Actor: "operator", RequestID: "initial"}
		if _, err := s.CreateNamespace(ctx, input, meta); err != nil {
			t.Fatal(err)
		}
		input.Version = 1
		input.DisplayName = "After"
		broken := control.NewClickHouseStore(&interruptedWrite{newIntegrationConn(t), stage}, s.TenantID())
		meta.RequestID = "broken"
		_, err := broken.UpdateNamespace(ctx, input.ID, input, meta)
		if !errors.Is(err, control.ErrStoreUnavailable) {
			t.Fatalf("stage %d: %v", stage, err)
		}
		checkInterruptedAudit(t, s, stage, meta)
		current, err := s.GetNamespace(ctx, input.ID)
		if err != nil {
			t.Fatal(err)
		}
		meta.RequestID = "retry"
		_, err = s.UpdateNamespace(ctx, input.ID, input, meta)
		if stage == 3 {
			if current.Version != 2 || current.DisplayName != "After" || !errors.Is(err, control.ErrVersionConflict) {
				t.Fatalf("committed: %+v %v", current, err)
			}
		} else if current.Version != 1 || current.DisplayName != "Before" || err != nil {
			t.Fatalf("before write: %+v %v", current, err)
		}
		final, err := s.GetNamespace(ctx, input.ID)
		if err != nil || final.Version != 2 || final.DisplayName != "After" {
			t.Fatalf("retry: %+v %v", final, err)
		}
	}
}

func TestManagementCancellation(t *testing.T) {
	s := newIntegrationStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	meta := control.Mutation{}
	_, a := s.CreateProvider(ctx, control.ProviderInput{}, meta)
	_, b := s.UpdateProvider(ctx, "source", control.ProviderInput{}, meta)
	_, c := s.CreateSegment(ctx, control.SegmentInput{}, meta)
	_, d := s.UpdateSegment(ctx, "sports", control.SegmentInput{}, meta)
	_, e := s.CreateNamespace(ctx, control.NamespaceInput{}, meta)
	_, f := s.ListAudit(ctx, control.AuditQuery{})
	_, g := s.UnfinishedIntents(ctx, 0, 0)
	_, h := s.PruneDuplicateVersions(ctx, false)
	_, i := s.ListNamespaces(ctx)
	for n, err := range []error{a, b, c, d, e, f, g, h, i} {
		if !errors.Is(err, control.ErrStoreUnavailable) {
			t.Fatalf("cancelled operation %d: %v", n, err)
		}
	}
	entries, err := s.ListAudit(t.Context(), control.AuditQuery{})
	if err != nil || len(entries) != 0 {
		t.Fatalf("audit after cancellation: %+v %v", entries, err)
	}
}

func checkInterruptedAudit(t *testing.T, s *control.ClickHouseStore, stage int, meta control.Mutation) {
	t.Helper()
	ctx := t.Context()
	entries, err := s.ListAudit(ctx, control.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	intents := 0
	for _, e := range entries {
		if e.RequestID == "broken" {
			if e.Phase != control.PhaseIntent || e.Actor != meta.Actor {
				t.Fatalf("unexpected audit: %+v", e)
			}
			intents++
		}
	}
	if intents != min(stage-1, 1) {
		t.Fatalf("stage %d: %d intents", stage, intents)
	}

}

func TestManagementReconciliation(t *testing.T) {
	s, other := newIntegrationStore(t), newIntegrationStore(t)
	conn := newIntegrationConn(t)
	ctx := t.Context()
	// Seed an expired intent and a matching outcome belonging to a different tenant.
	id := uuid.New()
	seed := func(tenant uuid.UUID, phase string) {
		t.Helper()
		if err := conn.Exec(ctx, `INSERT INTO dmp_control_audit
 (tenant_id,audit_id,occurred_at,phase,intent_id,resource_id)
 SELECT ?,generateUUIDv4(),now()-INTERVAL 10 MINUTE,?,?,'account'`, tenant, phase, id); err != nil {
			t.Fatal(err)
		}
	}
	seed(s.TenantID(), control.PhaseIntent)
	seed(other.TenantID(), control.PhaseOutcome)
	rows, err := s.UnfinishedIntents(ctx, 0, 0)
	if err != nil || len(rows) != 1 || rows[0].IntentID != id.String() || rows[0].ResourceID != "account" {
		t.Fatalf("pending: %+v %v", rows, err)
	}
	seed(s.TenantID(), control.PhaseOutcome)
	rows, err = s.UnfinishedIntents(ctx, 0, 0)
	if err != nil || len(rows) != 0 {
		t.Fatalf("reconciled: %+v %v", rows, err)
	}
}
