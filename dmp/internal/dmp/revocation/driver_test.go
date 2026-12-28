package revocation

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
)

// Supply driver results in order. Only real ClickHouse tests exercise SQL.
type revocationDriver struct {
	clickhouse.Conn
	t       *testing.T
	reads   []*historyRows
	batches []*historyBatch
	deletes [][]any
}

type historyRows struct {
	driver.Rows
	args     []any
	data     [][]any
	terminal error
	closed   bool
}

func (r *historyRows) Next() bool   { return len(r.data) > 0 }
func (r *historyRows) Err() error   { return r.terminal }
func (r *historyRows) Close() error { r.closed = true; return nil }
func (r *historyRows) Scan(dest ...any) error {
	row := r.data[0]
	r.data = r.data[1:]
	if len(dest) != len(row) {
		return errors.New("unexpected column count")
	}
	for i, v := range row {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
	}
	return nil
}

func (c *revocationDriver) Query(_ context.Context, _ string, args ...any) (driver.Rows, error) {
	c.t.Helper()
	if len(c.reads) == 0 {
		c.t.Fatalf("unexpected query arguments %v", args)
	}
	r := c.reads[0]
	c.reads = c.reads[1:]
	if !reflect.DeepEqual(args, r.args) {
		c.t.Fatalf("query arguments %v, want %v", args, r.args)
	}
	c.t.Cleanup(func() {
		if !r.closed {
			c.t.Error("unclosed result")
		}
	})
	return r, nil
}

func (c *revocationDriver) Exec(_ context.Context, _ string, args ...any) error {
	c.deletes = append(c.deletes, args)
	return nil
}

type historyBatch struct {
	driver.Batch
	data    [][]any
	sendErr error
	sent    bool
}

func (c *revocationDriver) PrepareBatch(_ context.Context, _ string, _ ...driver.PrepareBatchOption) (driver.Batch, error) {
	c.t.Helper()
	if len(c.batches) == 0 {
		c.t.Fatal("unexpected batch")
	}
	b := c.batches[0]
	c.batches = c.batches[1:]
	return b, nil
}
func (b *historyBatch) Append(args ...any) error { b.data = append(b.data, args); return nil }
func (b *historyBatch) Send() error              { b.sent = true; return b.sendErr }

func TestImportAndReplayCompletedHistory(t *testing.T) {
	ctx := t.Context()
	tenant, id, expired, snapshot := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	boundary := now.Add(-90 * 24 * time.Hour)
	completed := boundary.Add(time.Millisecond)
	first := boundary.Add(-time.Hour)
	token := strings.Repeat("a", 64)
	subject := []any{tenant, "privacy", token}
	tombstones, purge := &historyBatch{}, &historyBatch{}
	c := &revocationDriver{t: t, reads: []*historyRows{
		{args: []any{tenant}, data: [][]any{
			{expired, "privacy", token, uint16(1), first, first, "old"},
			{id, "privacy", token, uint16(2), completed, completed, "late"},
			{id, "privacy", token, uint16(1), first, first, "first"},
		}},
		{args: []any{tenant}, data: [][]any{{expired, boundary}, {id, completed}}},
		{args: subject, data: [][]any{{snapshot, uint64(3)}}},
		{args: subject, data: [][]any{{uint64(0)}}}, {args: subject, data: [][]any{{uint64(0)}}},
		{args: subject}, {args: subject, data: [][]any{{uint64(0)}}}, {args: subject, data: [][]any{{uint64(0)}}},
	}, batches: []*historyBatch{tombstones, purge}}
	s := NewStore(c, tenant)
	s.now = func() time.Time { return now }
	dir := filepath.Join(t.TempDir(), "journal")
	startJournal(ctx, t, s, dir)
	defer checkJournalClose(t, s.CloseJournal)
	want := [][]any{{tenant, "privacy", token, uint16(1), id, first, first, "first"}, {tenant, "privacy", token, uint16(2), id, first, first, "first"}}
	if !tombstones.sent || !reflect.DeepEqual(tombstones.data, want) {
		t.Fatalf("replayed %v", tombstones.data)
	}
	if !purge.sent || !reflect.DeepEqual(purge.data, [][]any{{tenant, snapshot, "privacy", token, uint64(3), "revocation_purge", now}}) {
		t.Fatalf("audit %v", purge.data)
	}
	if len(c.reads) != 0 || !reflect.DeepEqual(c.deletes, [][]any{subject, subject, subject, subject}) {
		t.Fatalf("purge calls %v", c.deletes)
	}
	entry := s.journal.entries[id.String()]
	if len(s.journal.entries) != 1 || entry.Request.EffectiveAt != nil || entry.CompletedAt == nil || !entry.CompletedAt.Equal(completed) {
		t.Fatalf("imported %+v", entry)
	}
	now = now.Add(time.Millisecond)
	if err := s.ExpireJournal(); err != nil || len(s.journal.entries) != 0 {
		t.Fatalf("expiry %v: %v", s.journal.entries, err)
	}
}

func TestIncompleteHistoryCannotOpen(t *testing.T) {
	for _, fault := range []string{"namespace", "late", "tokens", "completions"} {
		t.Run(fault, func(t *testing.T) {
			tenant, id := uuid.New(), uuid.New()
			at := time.Now().UTC()
			token := strings.Repeat("b", 64)
			tokens := &historyRows{args: []any{tenant}, data: [][]any{{id, "privacy", token, uint16(1), at, at, ""}}}
			completions := &historyRows{args: []any{tenant}, data: [][]any{{id, at}}}
			switch fault {
			case "namespace":
				tokens.data = append(tokens.data, []any{id, "other", token, uint16(2), at, at, ""})
			case "late":
				completions.data[0][1] = at.Add(-time.Millisecond)
			case "tokens":
				tokens.terminal = context.Canceled
			case "completions":
				completions.terminal = context.Canceled
			}
			s := NewStore(&revocationDriver{t: t, reads: []*historyRows{tokens, completions}}, tenant)
			dir := filepath.Join(t.TempDir(), "partial")
			err := s.InitializeJournal(t.Context(), dir)
			if err == nil || (!errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "historical")) {
				t.Fatalf("import %v", err)
			}
			if err = s.EnableJournal(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "incomplete") {
				t.Fatalf("open %v", err)
			}
		})
	}
}

func TestStatusRetryPreservesCompletion(t *testing.T) {
	ctx := t.Context()
	tenant, id := uuid.New(), uuid.New()
	at := time.Now().UTC().Truncate(time.Millisecond)
	key := []any{tenant, id}
	previous := []any{id, uint64(7), OnlinePending, DeleteCompleted, []uint16{1}, uint64(8), uint64(0), at.Add(-time.Hour)}
	latest := []any{id, uint64(8), OnlineDenied, DeleteCompleted, []uint16{}, uint64(9), uint64(3), at}
	failed, retry := &historyBatch{sendErr: context.DeadlineExceeded}, &historyBatch{}
	c := &revocationDriver{t: t, reads: []*historyRows{
		{args: key, data: [][]any{previous}}, {args: key, data: [][]any{previous}},
		{args: []any{tenant, uint64(50)}, data: [][]any{latest}},
		{args: []any{tenant, tenant, at.UnixMilli(), uint64(200)}, terminal: context.Canceled},
	}, batches: []*historyBatch{failed, retry}}
	s := NewStore(c, tenant)
	s.now = func() time.Time { return at }
	input := Status{RevocationID: id.String(), OnlineStatus: OnlineDenied, PhysicalDeleteStatus: DeletePending, GateEpoch: 9, DrainedLookupCount: 3}
	if _, err := s.AppendStatus(ctx, input); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("failed send %v", err)
	}
	got, err := s.AppendStatus(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []*historyBatch{failed, retry} {
		if !b.sent || !reflect.DeepEqual(b.data, [][]any{append([]any{tenant}, latest...)}) {
			t.Fatalf("status write %v", b.data)
		}
	}
	list, err := s.ListStatuses(ctx, 201)
	if err != nil || !reflect.DeepEqual(list, []Status{got}) {
		t.Fatalf("statuses %+v %v", list, err)
	}
	if _, err = s.ListPendingPurges(ctx, at, 0); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("partial pending list %v", err)
	}
}

func TestRecordRetryUsesJournalReceipt(t *testing.T) {
	ctx := t.Context()
	tenant := uuid.New()
	r := recoveryRequest(t)
	r.Tokens = r.Tokens[:1]
	id := uuid.MustParse(r.RevocationID)
	first := time.Now().UTC().Truncate(time.Millisecond)
	now := first
	failed, retry, status := &historyBatch{sendErr: context.Canceled}, &historyBatch{}, &historyBatch{}
	c := &revocationDriver{t: t, reads: []*historyRows{
		{args: []any{tenant}}, {args: []any{tenant}}, {args: []any{tenant, id}}, {args: []any{tenant, id}},
		{args: []any{tenant, id}, data: [][]any{{r.Namespace, r.Tokens[0].Token, uint16(1), ""}}},
	}, batches: []*historyBatch{failed, retry, status}}
	s := NewStore(c, tenant)
	s.now = func() time.Time { return now }
	dir := filepath.Join(t.TempDir(), "journal")
	startJournal(ctx, t, s, dir)
	defer checkJournalClose(t, s.CloseJournal)
	if err := s.Record(ctx, r); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("first send %v", err)
	}
	now = now.Add(time.Hour)
	if err := s.Record(ctx, r); err != nil {
		t.Fatal(err)
	}
	if !retry.sent || !failed.sent || !reflect.DeepEqual(retry.data, failed.data) || retry.data[0][6] != first {
		t.Fatalf("retry %v", retry.data)
	}
	got, err := s.AppendStatus(ctx, Status{RevocationID: r.RevocationID, OnlineStatus: OnlineDenied, PhysicalDeleteStatus: DeleteCompleted})
	if err != nil || !status.sent || got.StatusVersion != 1 || !got.UpdatedAt.Equal(now) {
		t.Fatalf("completion %+v %v", got, err)
	}
	now = now.Add(90 * 24 * time.Hour)
	if err = s.ExpireJournal(); err != nil {
		t.Fatal(err)
	}
	if err = s.Record(ctx, r); !errors.Is(err, ErrInvalidRequest) || len(c.reads) != 0 {
		t.Fatalf("reuse %v", err)
	}
}

func TestPurgeSurvivorsPreventAudit(t *testing.T) {
	tenant := uuid.New()
	token := strings.Repeat("a", 64)
	args := []any{tenant, "privacy", token}
	c := &revocationDriver{t: t, reads: []*historyRows{
		{args: []any{tenant}, data: [][]any{{"privacy", token, uint16(2), "requested"}}},
		{args: args, data: [][]any{{uuid.New(), uint64(2)}}},
		{args: args, data: [][]any{{uint64(0)}}}, {args: args, data: [][]any{{uint64(1)}}},
	}}
	s := NewStore(c, tenant)
	facts, err := s.Tombstones(t.Context())
	if err != nil || !reflect.DeepEqual(facts, []Tombstone{{Namespace: "privacy", Token: token, KeyVersion: 2, ReasonCode: "requested"}}) {
		t.Fatalf("facts %v %v", facts, err)
	}
	n, err := s.PurgeSubject(t.Context(), "privacy", token)
	if n != 0 || !errors.Is(err, ErrStoreUnavailable) || len(c.reads) != 0 || len(c.deletes) != 2 {
		t.Fatalf("purged %d: %v", n, err)
	}
}

func startJournal(ctx context.Context, t *testing.T, s *Store, dir string) {
	t.Helper()
	if err := s.InitializeJournal(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableJournal(ctx, dir); err != nil {
		t.Fatal(err)
	}
}
