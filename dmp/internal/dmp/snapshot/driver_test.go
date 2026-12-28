package snapshot

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
)

// Replay typed driver responses only. SQL and persistence require ClickHouse.
type snapshotDriver struct {
	clickhouse.Conn
	t          *testing.T
	tenant, id uuid.UUID
	store      *Store
	reads      []*snapshotRows
	writes     []*snapshotBatch
	deleted    []any
}
type snapshotRows struct {
	driver.Rows
	args               []any
	data               [][]any
	queryErr, terminal error
	closed             bool
}

func (r *snapshotRows) Next() bool   { return len(r.data) > 0 }
func (r *snapshotRows) Close() error { r.closed = true; return nil }
func (r *snapshotRows) Err() error   { return r.terminal }
func (r *snapshotRows) Scan(dest ...any) error {
	row := r.data[0]
	r.data = r.data[1:]
	if len(row) != len(dest) {
		return errors.New("column count")
	}
	for i, v := range row {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
	}
	return nil
}
func (c *snapshotDriver) Query(_ context.Context, _ string, args ...any) (driver.Rows, error) {
	c.t.Helper()
	if len(c.reads) == 0 {
		c.t.Fatalf("unexpected read %v", args)
	}
	r := c.reads[0]
	c.reads = c.reads[1:]
	if !reflect.DeepEqual(args, r.args) {
		c.t.Fatalf("bindings %v want %v", args, r.args)
	}
	if r.queryErr != nil {
		return nil, r.queryErr
	}
	c.t.Cleanup(func() {
		if !r.closed {
			c.t.Error("unclosed rows")
		}
	})
	return r, nil
}
func (c *snapshotDriver) Exec(_ context.Context, _ string, args ...any) error {
	if c.deleted != nil {
		c.t.Fatal("repeated delete")
	}
	c.deleted = args
	return nil
}

type snapshotBatch struct {
	driver.Batch
	table                          string
	data                           [][]any
	prepareErr, appendErr, sendErr error
	aborted, sent                  bool
}

func (c *snapshotDriver) PrepareBatch(_ context.Context, q string, _ ...driver.PrepareBatchOption) (driver.Batch, error) {
	c.t.Helper()
	if len(c.writes) == 0 {
		c.t.Fatalf("unexpected write %s", q)
	}
	b := c.writes[0]
	c.writes = c.writes[1:]
	if strings.Fields(q)[2] != b.table {
		c.t.Fatalf("expected %s, got %s", b.table, q)
	}
	if b.prepareErr != nil {
		return nil, b.prepareErr
	}
	c.t.Cleanup(func() {
		if b.aborted != (b.appendErr != nil) || b.sent == b.aborted {
			c.t.Errorf("invalid batch end %+v", b)
		}
	})
	return b, nil
}
func (b *snapshotBatch) Append(args ...any) error { b.data = append(b.data, args); return b.appendErr }
func (b *snapshotBatch) Abort() error             { b.aborted = true; return nil }
func (b *snapshotBatch) Send() error              { b.sent = true; return b.sendErr }

var created = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
var token = strings.Repeat("a", 64)
var member = []any{token, uint16(2), "seg-1"}
var digest = Checksum([]MemberKey{{SubjectToken: token, SubjectKeyVersion: 2, SegmentID: "seg-1"}})

func newDriver(t *testing.T) *snapshotDriver {
	c := &snapshotDriver{t: t, tenant: uuid.New(), id: uuid.New()}
	c.store = NewStore(c, testDefinitions{}, c.tenant)
	c.store.now = func() time.Time { return created.Add(time.Hour) }
	t.Cleanup(func() {
		if len(c.reads)+len(c.writes) != 0 {
			t.Errorf("unused reads %d writes %d", len(c.reads), len(c.writes))
		}
	})
	return c
}
func (c *snapshotDriver) read(rows ...[]any) *snapshotRows {
	r := &snapshotRows{args: []any{c.tenant, c.id}, data: rows}
	c.reads = append(c.reads, r)
	return r
}
func (c *snapshotDriver) write(table string) *snapshotBatch {
	b := &snapshotBatch{table: table}
	c.writes = append(c.writes, b)
	return b
}
func (c *snapshotDriver) job(status string, purged uint64) {
	c.read([]any{c.id, "provider", "privacy", uint16(1), "v1", uint64(1), digest, status, "", uint64(7), created, created})
	c.read([]any{uint64(20), uint64(1)})
	c.read([]any{uint64(1)})
	c.read([]any{purged})
}
func (c *snapshotDriver) publication() []any {
	return []any{"provider", "privacy", c.id, uint64(1), digest, created, c.store.now()}
}
func (c *snapshotDriver) checkState(b *snapshotBatch, status, reason string) {
	c.t.Helper()
	if len(b.data) != 1 {
		c.t.Fatal(b.data)
	}
	row := b.data[0]
	if row[0] != c.tenant || row[1] != c.id || row[11] != status || (reason == "" && row[12] != "") || !strings.Contains(row[12].(string), reason) || row[13] != uint64(8) || row[14] != created || row[15] != c.store.now() {
		c.t.Fatalf("state %v", row)
	}
}

type testDefinitions struct{}

func (testDefinitions) GetProvider(context.Context, string) (control.Provider, error) {
	return control.Provider{Namespace: "privacy", Status: control.StatusActive}, nil
}
func (testDefinitions) GetNamespace(context.Context, string) (control.Namespace, error) {
	return control.Namespace{Status: control.StatusActive}, nil
}
func (testDefinitions) ListSegments(context.Context) ([]control.Segment, error) {
	return []control.Segment{{ID: "seg-1", ProviderID: "provider", Status: control.StatusActive}, {ID: "foreign", ProviderID: "other", Status: control.StatusActive}}, nil
}

func TestPublishRecovery(t *testing.T) {
	c := newDriver(t)
	id := c.id.String()
	c.job(StatusVerified, 0)
	c.read()
	c.read(member)
	marker := c.write("dmp_snapshot_publication")
	failed := c.write("dmp_snapshot_import")
	failed.sendErr = context.DeadlineExceeded
	if _, err := c.store.Publish(t.Context(), id); !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	want := []any{c.tenant, "provider", "privacy", c.id, created, c.store.now(), uint64(1), digest}
	if !reflect.DeepEqual(marker.data, [][]any{want}) {
		t.Fatal(marker.data)
	}
	c.checkState(failed, StatusPublished, "")
	// A visible marker takes precedence even if a purge intervened.
	c.job(StatusVerified, 1)
	c.read(c.publication())
	repaired := c.write("dmp_snapshot_import")
	got, err := c.store.Publish(t.Context(), id)
	if err != nil || got.Status != StatusPublished || got.PurgedRows != 1 {
		t.Fatal(got, err)
	}
	c.checkState(repaired, StatusPublished, "")
	c.job(StatusPublished, 1)
	if got, err = c.store.Publish(t.Context(), id); err != nil || got.Status != StatusPublished {
		t.Fatal(got, err)
	}
}

func TestPublishGuards(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		purged       uint64
		rows         [][]any
		want         error
	}{
		{"unverified", StatusImporting, 0, nil, ErrNotVerified},
		{"purged", StatusVerified, 1, nil, ErrVerification},
		{"empty", StatusVerified, 0, nil, ErrVerification},
		{"count", StatusVerified, 0, [][]any{member, {token, uint16(1), "seg-1"}}, ErrVerification},
		{"version", StatusVerified, 0, [][]any{{token, uint16(1), "seg-1"}}, ErrVerification},
		{"marker read", StatusVerified, 0, nil, ErrStoreUnavailable},
		{"marker send", StatusVerified, 0, [][]any{member}, ErrStoreUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newDriver(t)
			c.job(tc.status, tc.purged)
			marker := c.read()
			if tc.name == "marker read" {
				marker.terminal = context.Canceled
			} else if tc.status == StatusVerified && tc.purged == 0 {
				c.read(tc.rows...)
			}
			if tc.name == "marker send" {
				c.write("dmp_snapshot_publication").sendErr = context.Canceled
			}
			if _, err := c.store.Publish(t.Context(), c.id.String()); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestImportBatchReplay(t *testing.T) {
	c := newDriver(t)
	ctx := t.Context()
	in := CreateJobInput{ProviderID: "provider", Namespace: "privacy", SchemaVersion: 1, SourceVersion: "v1", ExpectedRows: 1}
	first := c.write("dmp_snapshot_import")
	job, err := c.store.CreateJob(ctx, in)
	if err != nil || job.Status != StatusImporting || job.stateVersion != 1 {
		t.Fatal(job, err)
	}
	c.id = uuid.MustParse(job.SnapshotID)
	if c.id.Version() != 7 || first.data[0][0] != c.tenant || first.data[0][1] != c.id || first.data[0][13] != uint64(1) {
		t.Fatal(first.data)
	}
	row := MemberRow{SubjectToken: token, SubjectKeyVersion: 2, SegmentIDs: []string{"seg-1"}}
	rows := []MemberRow{row, row}
	bindings := []any{c.tenant, c.id, token}
	old := []any{token, uint16(1), "seg-1"}
	c.job(StatusImporting, 0)
	c.read(old).args = bindings
	members := c.write("dmp_membership_snapshot")
	lost := c.write("dmp_snapshot_import_batch")
	lost.sendErr = context.Canceled
	if _, err = c.store.AppendRows(ctx, job.SnapshotID, rows); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(members.data, [][]any{{c.tenant, "provider", "privacy", c.id, created, token, uint16(2), "seg-1", c.store.now()}}) {
		t.Fatal(members.data)
	}
	c.job(StatusImporting, 0)
	c.read(old, member).args = bindings
	replay := c.write("dmp_snapshot_import_batch")
	got, err := c.store.AppendRows(ctx, job.SnapshotID, rows)
	if err != nil || got != (AppendResult{SubmittedRows: 2, IdempotentRows: 1, DuplicateRows: 1}) {
		t.Fatal(got, err)
	}
	if !reflect.DeepEqual(replay.data[0][3:7], []any{uint64(2), uint64(0), uint64(1), uint64(1)}) || lost.data[0][2] == replay.data[0][2] {
		t.Fatal(replay.data)
	}
	c.job(StatusImporting, 0)
	row.SegmentIDs = []string{"foreign"}
	if _, err = c.store.AppendRows(ctx, job.SnapshotID, []MemberRow{row}); !errors.Is(err, ErrInvalidImport) {
		t.Fatal(err)
	}
}

func TestVerifyTransitions(t *testing.T) {
	for _, tc := range []struct {
		name               string
		purged, duplicates uint64
		rows               [][]any
		reason             string
	}{
		{"at limit", 0, 1, [][]any{member}, ""},
		{"over limit", 0, 2, [][]any{member}, "duplicate rate"},
		{"purged", 1, 0, nil, "purged"},
		{"empty", 0, 0, nil, "no membership"},
		{"count", 0, 0, [][]any{member, {token, uint16(1), "seg-1"}}, "row count mismatch"},
		{"digest", 0, 0, [][]any{{token, uint16(1), "seg-1"}}, "checksum mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newDriver(t)
			c.job(StatusImporting, tc.purged)
			c.reads[1].data[0][1] = tc.duplicates
			c.read(tc.rows...)
			b := c.write("dmp_snapshot_import")
			got, err := c.store.Verify(t.Context(), c.id.String())
			status := StatusVerified
			var want error
			if tc.reason != "" {
				status = StatusFailed
				want = ErrVerification
			}
			if !errors.Is(err, want) || got.Status != status || got.StoredRows != uint64(len(tc.rows)) {
				t.Fatal(got, err)
			}
			c.checkState(b, status, tc.reason)
		})
	}
	for status, want := range map[string]error{StatusVerified: nil, StatusPublished: ErrSealed, StatusFailed: ErrJobState} {
		c := newDriver(t)
		c.job(status, 0)
		if got, err := c.store.Verify(t.Context(), c.id.String()); !errors.Is(err, want) || got.Status != status {
			t.Fatal(got, err)
		}
	}
}

func TestSnapshotReads(t *testing.T) {
	c := newDriver(t)
	ctx := t.Context()
	id := c.id.String()
	c.job(StatusPublished, 3)
	c.reads[0].args = []any{c.tenant, c.tenant}
	jobs, err := c.store.ListJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].SnapshotID != id || jobs[0].SubmittedRows != 20 || jobs[0].StoredRows != 1 || jobs[0].PurgedRows != 3 {
		t.Fatal(jobs, err)
	}
	c.read(c.publication()).args = []any{c.tenant, c.tenant}
	pubs, err := c.store.ListCurrentPublications(ctx)
	if err != nil || len(pubs) != 1 || pubs[0].SnapshotID != id || pubs[0].Checksum != digest {
		t.Fatal(pubs, err)
	}
	c.job(StatusPublished, 3)
	if n, err := c.store.PurgedRows(ctx, id); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestCreatedBeforeBoundary(t *testing.T) {
	c := newDriver(t)
	ctx := t.Context()
	id := c.id.String()
	for _, cut := range []time.Time{created, created.Add(time.Millisecond)} {
		c.job(StatusPublished, 0)
		if before, err := c.store.CreatedBefore(ctx, id, cut); err != nil || before != created.Before(cut) {
			t.Fatal(before, err)
		}
	}
}

func TestResolveBindings(t *testing.T) {
	c := newDriver(t)
	ctx := t.Context()
	in := ResolveInput{ProviderID: "provider", Namespace: "privacy", SubjectToken: token, MaxSegments: 2}
	identity := []any{"provider", "privacy", c.id}
	for _, id := range []string{"", c.id.String()} {
		in.SnapshotID = id
		r := c.read(identity)
		if id == "" {
			r.args = []any{c.tenant, "provider", "privacy"}
		}
		c.read([]any{"seg-1"}).args = []any{c.tenant, "provider", "privacy", c.id, token, uint64(2)}
		got, err := c.store.Resolve(ctx, in)
		if err != nil || got.SnapshotID != c.id.String() || len(got.Segments) != 1 || got.Segments[0].ID != "seg-1" {
			t.Fatal(got, err)
		}
	}
	c.read(identity, identity)
	if _, err := c.store.Resolve(ctx, in); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatal(err)
	}
	c.read([]any{"other", "privacy", c.id})
	if _, err := c.store.Resolve(ctx, in); !errors.Is(err, ErrNoPublication) {
		t.Fatal(err)
	}
	c.read()
	if _, err := c.store.Resolve(ctx, in); !errors.Is(err, ErrNoPublication) {
		t.Fatal(err)
	}
}

func TestRetentionRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		count        uint64
		want         error
	}{
		{"published", StatusPublished, 0, ErrPublished},
		{"marker", StatusVerified, 0, ErrPublished},
		{"residual", StatusVerified, 1, ErrStoreUnavailable},
		{"retire", StatusVerified, 1, nil},
		{"retired", StatusRetired, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newDriver(t)
			c.job(tc.status, 0)
			if tc.status != StatusPublished {
				c.currentMarker(tc.name == "marker")
			}
			var state *snapshotBatch
			if tc.count != 0 {
				c.read(member)
				after := c.read()
				if tc.name == "residual" {
					after.data = [][]any{member}
				}
				if tc.name == "retire" {
					state = c.write("dmp_snapshot_import")
				}
			}
			count, want := tc.count, tc.want
			n, err := c.store.DeleteSnapshot(t.Context(), c.id.String())
			if !errors.Is(err, want) || n != count {
				t.Fatal(n, err)
			}
			var bindings []any
			if count > 0 {
				bindings = []any{c.tenant, c.id}
			}
			if !reflect.DeepEqual(c.deleted, bindings) {
				t.Fatal(c.deleted)
			}
			if state != nil {
				c.checkState(state, StatusRetired, "retention deletion")
			}
		})
	}
}

func TestJobReadFaultsStopPublication(t *testing.T) {
	for index, stage := range []string{"state", "totals", "stored", "purged"} {
		for _, fault := range []string{"query", "scan", "stream"} {
			t.Run(stage+"/"+fault, func(t *testing.T) {
				c := newDriver(t)
				c.job(StatusVerified, 0)
				c.reads = c.reads[:index+1]
				r := c.reads[index]
				switch fault {
				case "query":
					r.queryErr = context.DeadlineExceeded
				case "scan":
					r.data = [][]any{{}}
				case "stream":
					r.data = nil
					r.terminal = context.DeadlineExceeded
				}
				got, err := c.store.Publish(t.Context(), c.id.String())
				if !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, context.DeadlineExceeded) || got.SnapshotID != "" {
					t.Fatal(got, err)
				}
			})
		}
	}
}

func TestAppendFaults(t *testing.T) {
	for _, table := range []string{"dmp_membership_snapshot", "dmp_snapshot_import_batch"} {
		for _, fault := range []string{"prepare", "append", "send"} {
			t.Run(table+"/"+fault, func(t *testing.T) {
				c := newDriver(t)
				c.job(StatusImporting, 0)
				c.read().args = []any{c.tenant, c.id, token}
				if table == "dmp_snapshot_import_batch" {
					c.write("dmp_membership_snapshot")
				}
				b := c.write(table)
				switch fault {
				case "prepare":
					b.prepareErr = context.Canceled
				case "append":
					b.appendErr = context.Canceled
				case "send":
					b.sendErr = context.Canceled
				}
				got, err := c.store.AppendRows(t.Context(), c.id.String(), []MemberRow{{SubjectToken: token, SubjectKeyVersion: 2, SegmentIDs: []string{"seg-1"}}})
				if !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, context.Canceled) || got != (AppendResult{}) {
					t.Fatal(got, err)
				}
			})
		}
	}
}

func (c *snapshotDriver) currentMarker(found bool) {
	current := c.read()
	current.args = []any{c.tenant, "provider", "privacy"}
	if found {
		current.data = [][]any{c.publication()}
	}
}
