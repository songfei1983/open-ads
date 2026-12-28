package control

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// Script ordered replies independently of writes. Only the generated revision
// is echoed back when the script calls for a winning read-back.
type controlConn struct {
	driver.Conn
	t       *testing.T
	tenant  uuid.UUID
	query   func(string, []any) (driver.Rows, error)
	writes  [][]any
	fail    int
	fault   string
	aborted bool
	deletes int
}

func contractStore(t *testing.T) (*ClickHouseStore, *controlConn) {
	c := &controlConn{t: t, tenant: uuid.New()}
	return NewClickHouseStore(c, c.tenant), c
}

type controlRows struct {
	driver.Rows
	data [][]any
	end  error
}

func (r *controlRows) Next() bool   { return len(r.data) > 0 }
func (r *controlRows) Close() error { return nil }
func (r *controlRows) Err() error   { return r.end }
func (r *controlRows) Scan(dest ...any) error {
	row := r.data[0]
	r.data = r.data[1:]
	if len(row) != len(dest) {
		return errors.New("bad projection")
	}
	for i, v := range row {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
	}
	return nil
}

func (c *controlConn) Query(ctx context.Context, q string, args ...any) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !strings.Contains(q, "WHERE tenant_id = ?") || args[0] != c.tenant {
		c.t.Fatalf("unbound query %s %v", q, args)
	}
	return c.query(strings.Join(strings.Fields(q), " "), args)
}

type controlBatch struct {
	driver.Batch
	c     *controlConn
	row   []any
	fault string
}

func (c *controlConn) PrepareBatch(ctx context.Context, q string, _ ...driver.PrepareBatchOption) (driver.Batch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(q, "INSERT INTO dmp_") {
		c.t.Fatal(q)
	}
	b := &controlBatch{c: c}
	if len(c.writes)+1 == c.fail {
		b.fault = c.fault
	}
	if b.fault == "prepare" {
		return nil, ErrNotFound
	}
	return b, nil
}
func (b *controlBatch) Append(v ...any) error {
	if v[0] != b.c.tenant {
		b.c.t.Fatal("wrong tenant on insert")
	}
	if b.fault == "append" {
		return ErrNotFound
	}
	b.row = v
	return nil
}
func (b *controlBatch) Abort() error { b.c.aborted = true; return nil }
func (b *controlBatch) Send() error {
	if b.fault == "send" {
		return ErrNotFound
	}
	b.c.writes = append(b.c.writes, b.row)
	return nil
}

var contractTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func definitionReply(kind string, v uint64, rev uuid.UUID) []any {
	switch kind {
	case "namespace":
		return []any{"ns", v, rev, "Account", HashingAlgorithmHMACSHA256, uint16(1), uint8(2), StatusActive, contractTime}
	case "provider":
		return []any{"src", v, rev, "Source", "ns", "lic", StatusActive, contractTime}
	default:
		return []any{"seg", v, rev, "src", "Sports", "Sport", StatusActive, contractTime, contractTime}
	}
}

type definitionCase struct {
	kind, id, column, table, parent string
	mutate                          func(context.Context, *ClickHouseStore, uint64) (uint64, error)
}

func definitionCases() []definitionCase {
	m := Mutation{Actor: "operator", RequestID: "req"}
	return []definitionCase{
		{"namespace", "ns", "namespace", "dmp_namespace_version", "", func(ctx context.Context, s *ClickHouseStore, v uint64) (uint64, error) {
			in := NamespaceInput{ID: "ns", Version: v, DisplayName: "Account", HashingAlgorithm: HashingAlgorithmHMACSHA256, SubjectKeyVersion: 1, RetentionMonths: 2}
			var x Namespace
			var err error
			if v == 0 {
				x, err = s.CreateNamespace(ctx, in, m)
			} else {
				x, err = s.UpdateNamespace(ctx, in.ID, in, m)
			}
			return x.Version, err
		}},
		{"provider", "src", "provider_id", "dmp_provider_version", "namespace", func(ctx context.Context, s *ClickHouseStore, v uint64) (uint64, error) {
			in := ProviderInput{ID: "src", Version: v, DisplayName: "Source", Namespace: "ns", LicenseVersion: "lic"}
			var x Provider
			var err error
			if v == 0 {
				x, err = s.CreateProvider(ctx, in, m)
			} else {
				x, err = s.UpdateProvider(ctx, in.ID, in, m)
			}
			return x.Version, err
		}},
		{"segment", "seg", "segment_id", "dmp_segment_definition_version", "provider", func(ctx context.Context, s *ClickHouseStore, v uint64) (uint64, error) {
			in := SegmentInput{ID: "seg", Version: v, ProviderID: "src", Name: "Sports", Description: "Sport", ValidFrom: &contractTime}
			var x Segment
			var err error
			if v == 0 {
				x, err = s.CreateSegment(ctx, in, m)
			} else {
				x, err = s.UpdateSegment(ctx, in.ID, in, m)
			}
			return x.Version, err
		}},
	}
}

func (d definitionCase) script(c *controlConn, v uint64, mode string) {
	c.query = func(q string, a []any) (driver.Rows, error) {
		if len(c.writes) != 1 && len(c.writes) != 2 {
			c.t.Fatal("read outside mutation")
		}
		if d.parent != "" && v == 0 && a[1] != d.id {
			return d.parentReply(c, q, a, mode)
		}
		if a[1] != d.id || !strings.Contains(q, "FROM "+d.table+" WHERE tenant_id = ? AND "+d.column+" = ? ORDER BY "+d.column+" ASC, version DESC, revision_id ASC") {
			c.t.Fatalf("read %s %v", q, a)
		}
		if len(c.writes) == 1 {
			return d.currentReply(v, mode)
		}
		return d.readBack(c, v, mode)
	}
}
func (d definitionCase) parentReply(c *controlConn, q string, a []any, mode string) (driver.Rows, error) {
	p := definitionCases()[0]
	if d.parent == "provider" {
		p = definitionCases()[1]
	}
	if a[1] != p.id || !strings.Contains(q, "FROM "+p.table+" ") {
		c.t.Fatalf("parent %s %v", q, a)
	}
	if mode == "orphan" {
		return &controlRows{}, nil
	}
	return &controlRows{data: [][]any{definitionReply(d.parent, 1, uuid.New())}}, nil
}
func (d definitionCase) currentReply(v uint64, mode string) (driver.Rows, error) {
	if mode == "read" {
		return nil, ErrNotFound
	}
	if mode == "missing" || v == 0 && mode != "conflict" {
		return &controlRows{}, nil
	}
	current := v
	if mode == "conflict" {
		current++
	}
	return &controlRows{data: [][]any{definitionReply(d.kind, current, uuid.New())}}, nil
}
func (d definitionCase) readBack(c *controlConn, v uint64, mode string) (driver.Rows, error) {
	if mode == "readback" {
		return nil, ErrNotFound
	}
	row := c.writes[1]
	i := 1
	if d.kind == "segment" {
		i++
	}
	if row[i] != d.id || row[i+1] != v+1 {
		c.t.Fatalf("definition %v", row)
	}
	rev := row[i+2].(uuid.UUID)
	if mode != "lost" {
		return &controlRows{data: [][]any{definitionReply(d.kind, v+1, rev)}}, nil
	}
	rev = uuid.Nil
	return &controlRows{data: [][]any{definitionReply(d.kind, v+1, rev), definitionReply(d.kind, v+1, row[i+2].(uuid.UUID))}}, nil
}

func TestDefinitionAppendContract(t *testing.T) {
	for _, d := range definitionCases() {
		for _, v := range []uint64{0, 1} {
			action := ActionCreate
			conflict := ErrAlreadyExists
			if v != 0 {
				action = ActionUpdate
				conflict = ErrVersionConflict
			}
			for _, tc := range []struct {
				mode    string
				want    error
				outcome string
				n       int
			}{
				{"win", nil, OutcomeAccepted, 3}, {"lost", ErrVersionConflict, OutcomeConflict, 3}, {"conflict", conflict, OutcomeConflict, 2},
				{"missing", ErrNotFound, OutcomeNotFound, 2}, {"orphan", ErrInvalidDefinition, OutcomeRejected, 2},
				{"read", ErrStoreUnavailable, "", 1}, {"readback", ErrStoreUnavailable, "", 2},
			} {
				if tc.mode == "missing" && v == 0 || tc.mode == "orphan" && (v != 0 || d.parent == "") {
					continue
				}
				t.Run(d.kind+"/"+action+"/"+tc.mode, func(t *testing.T) {
					s, c := contractStore(t)
					d.script(c, v, tc.mode)
					got, err := d.mutate(t.Context(), s, v)
					if !errors.Is(err, tc.want) || err == nil && got != v+1 || len(c.writes) != tc.n {
						t.Fatalf("version %d error %v writes %v", got, err, c.writes)
					}
					d.checkAudit(c, v, action, tc.outcome)
				})
			}
		}
	}
}

func (d definitionCase) checkAudit(c *controlConn, v uint64, action, outcome string) {
	t := c.t
	n := len(c.writes)
	intent := c.writes[0]
	if intent[11] != PhaseIntent || intent[1] != intent[12] || intent[1] == uuid.Nil || intent[3] != "operator" || intent[8] != "req" {
		t.Fatal(intent)
	}
	if outcome != "" {
		last := c.writes[n-1]
		if last[11] != PhaseOutcome || last[12] != intent[1] || last[9] != outcome || last[4] != action || last[5] != d.kind || last[6] != d.id || n == 3 && last[7] != v+1 {
			t.Fatal(last)
		}
	}
}

func TestDefinitionBatchFailures(t *testing.T) {
	for _, d := range definitionCases() {
		for _, v := range []uint64{0, 1} {
			for i, fault := range []string{"prepare", "append", "send"} {
				s, c := contractStore(t)
				d.script(c, v, "win")
				c.fail = i + 1
				c.fault = fault
				_, err := d.mutate(t.Context(), s, v)
				if !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, ErrNotFound) || len(c.writes) != i || c.aborted != (i == 1) {
					t.Fatalf("%s v%d %s: %v writes %v", d.kind, v, fault, err, c.writes)
				}
			}
		}
	}
}

func (c *controlConn) Exec(_ context.Context, q string, a ...any) error {
	d := definitionCases()[c.deletes]
	if q != "ALTER TABLE "+d.table+" DELETE WHERE tenant_id = ? AND "+d.column+" = ? AND version = ? AND revision_id != ? SETTINGS mutations_sync = 1" || !reflect.DeepEqual(a, []any{c.tenant, d.id, uint64(2), c.tenant}) {
		c.t.Fatalf("delete %s %v", q, a)
	}
	c.deletes++
	if c.deletes == c.fail {
		return ErrNotFound
	}
	return nil
}

func TestPruneProgress(t *testing.T) {
	for _, tc := range []struct {
		dry                    bool
		fail, calls, completed int
		want                   error
	}{
		{true, 0, 0, 0, nil}, {false, 2, 2, 1, ErrStoreUnavailable}, {false, 0, 3, 3, nil},
	} {
		s, c := contractStore(t)
		c.fail = tc.fail
		i := 0
		c.query = func(q string, a []any) (driver.Rows, error) {
			d := definitionCases()[i]
			i++
			if len(a) != 1 || !strings.Contains(q, "min(revision_id) AS keeper FROM "+d.table+" WHERE tenant_id = ? GROUP BY "+d.column+", version HAVING rows > 1") {
				t.Fatal(q)
			}
			return &controlRows{data: [][]any{{d.id, uint64(2), uint64(3), c.tenant}}}, nil
		}
		r, err := s.PruneDuplicateVersions(t.Context(), tc.dry)
		if !errors.Is(err, tc.want) || r.DryRun != tc.dry || len(r.Groups) != 3 || r.RowsToDelete != 6 || c.deletes != tc.calls || int(r.MutationsFired) != tc.completed || r.DeletedRows != uint64(tc.completed*2) {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestRejectedAuditRecovery(t *testing.T) {
	s, c := contractStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.RecordRejected(ctx, Mutation{}, ActionCreate, "segment", "seg", "invalid"); !errors.Is(err, ErrStoreUnavailable) || len(c.writes) != 0 {
		t.Fatalf("cancel: %v", err)
	}
	if err := s.RecordRejected(t.Context(), Mutation{}, ActionCreate, "segment", "seg", "invalid"); err != nil {
		t.Fatal(err)
	}
	row := c.writes[0]
	if row[1] != row[12] || row[3] != "unknown" || row[9] != OutcomeRejected || row[10] != "invalid" || row[11] != PhaseOutcome {
		t.Fatal(row)
	}
}
func TestAuditBindings(t *testing.T) {
	s, c := contractStore(t)
	id := uuid.NewString()
	c.query = func(q string, a []any) (driver.Rows, error) {
		phase, outcome := PhaseOutcome, OutcomeRejected
		if strings.Contains(q, "NOT IN") {
			phase, outcome = PhaseIntent, ""
			if !strings.Contains(q, "INTERVAL 1 MINUTE AND intent_id NOT IN ( SELECT intent_id FROM dmp_control_audit WHERE tenant_id = ? AND phase = ? )") || !reflect.DeepEqual(a, []any{c.tenant, PhaseIntent, c.tenant, PhaseOutcome, uint64(100)}) {
				t.Fatalf("%s %v", q, a)
			}
		} else if !strings.Contains(q, "AND resource_type = ? AND resource_id = ? ORDER BY occurred_at DESC, audit_id DESC LIMIT ?") || !reflect.DeepEqual(a, []any{c.tenant, "segment", "seg", uint64(50)}) {
			t.Fatalf("%s %v", q, a)
		}
		return &controlRows{data: [][]any{{id, "operator", ActionCreate, "segment", "seg", uint64(0), "req", outcome, "", contractTime, id, phase}}}, nil
	}
	entries, err := s.ListAudit(t.Context(), AuditQuery{ResourceType: "segment", ResourceID: "seg", Limit: 201})
	if err != nil || len(entries) != 1 || entries[0].Outcome != OutcomeRejected || entries[0].ResourceID != "seg" {
		t.Fatalf("%v %v", entries, err)
	}
	entries, err = s.UnfinishedIntents(t.Context(), 0, 501)
	if err != nil || len(entries) != 1 || entries[0].IntentID != id || entries[0].Phase != PhaseIntent {
		t.Fatalf("%v %v", entries, err)
	}
}

func TestControlReadFailures(t *testing.T) {
	s, c := contractStore(t)
	for _, mode := range []string{"query", "scan", "stream"} {
		c.query = func(string, []any) (driver.Rows, error) {
			switch mode {
			case "query":
				return nil, ErrNotFound
			case "scan":
				return &controlRows{data: [][]any{{}}}, nil
			default:
				return &controlRows{end: ErrNotFound}, nil
			}
		}
		_, a := s.ListAudit(t.Context(), AuditQuery{})
		_, b := s.UnfinishedIntents(t.Context(), time.Minute, 1)
		_, d := s.PruneDuplicateVersions(t.Context(), false)
		_, n := s.ListNamespaces(t.Context())
		_, p := s.ListProviders(t.Context())
		_, g := s.ListSegments(t.Context())
		for _, err := range []error{a, b, d, n, p, g} {
			if !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, ErrNotFound) || c.deletes != 0 {
				t.Fatalf("%s: %v", mode, err)
			}
		}
	}
}

func TestDefinitionValidationAndReferences(t *testing.T) {
	ctx := t.Context()
	s, c := contractStore(t)
	_, n := s.CreateNamespace(ctx, NamespaceInput{}, Mutation{})
	_, p := s.CreateProvider(ctx, ProviderInput{}, Mutation{})
	_, g := s.CreateSegment(ctx, SegmentInput{}, Mutation{})
	for _, err := range []error{n, p, g} {
		if !errors.Is(err, ErrInvalidDefinition) {
			t.Fatal(err)
		}
	}
	if len(c.writes) != 3 {
		t.Fatal(c.writes)
	}
	for _, row := range c.writes {
		if row[11] != PhaseIntent {
			t.Fatal(row)
		}
	}
	for _, d := range definitionCases()[1:] {
		s, c := contractStore(t)
		d.script(c, 1, "win")
		var err error
		if d.kind == "provider" {
			_, err = s.UpdateProvider(ctx, d.id, ProviderInput{Version: 1, Namespace: "other", DisplayName: "Source", LicenseVersion: "lic"}, Mutation{Actor: "operator", RequestID: "req"})
		} else {
			_, err = s.UpdateSegment(ctx, d.id, SegmentInput{Version: 1, ProviderID: "other", Name: "Sports"}, Mutation{Actor: "operator", RequestID: "req"})
		}
		if !errors.Is(err, ErrImmutableField) || len(c.writes) != 2 {
			t.Fatalf("%s %v %v", d.kind, err, c.writes)
		}
		d.checkAudit(c, 1, ActionUpdate, OutcomeRejected)
	}
}
