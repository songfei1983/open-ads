package snapshot_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

// Fail one storage boundary while retaining real reads and all earlier writes.
type interruptedConn struct {
	clickhouse.Conn
	write, read string
}

func (c *interruptedConn) PrepareBatch(ctx context.Context, q string, opts ...driver.PrepareBatchOption) (driver.Batch, error) {
	if c.write != "" && strings.HasPrefix(q, "INSERT INTO "+c.write+" ") || c.write != "" && strings.HasPrefix(q, "INSERT INTO "+c.write+"\n") {
		return nil, context.DeadlineExceeded
	}
	return c.Conn.PrepareBatch(ctx, q, opts...)
}

func (c *interruptedConn) Query(ctx context.Context, q string, args ...any) (driver.Rows, error) {
	if c.read != "" && strings.Contains(q, c.read) {
		return nil, context.DeadlineExceeded
	}
	return c.Conn.Query(ctx, q, args...)
}

func TestImportRecoversAcrossWriteBoundaries(t *testing.T) {
	s, defs, tenant := newIntegrationStore(t)
	seedDefinitions(t, defs)
	ctx := t.Context()
	conn, err := clickhouseConn(ctx, t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestStore(t, conn.Close) })
	fault := &interruptedConn{Conn: conn}
	interrupted := snapshot.NewStore(fault, defs, tenant)
	input := snapshot.CreateJobInput{ProviderID: "dmp-provider-01", Namespace: "publisher-account-v1", SchemaVersion: 1, SourceVersion: "recovery", ExpectedRows: 1}
	fault.write = "dmp_snapshot_import"
	if _, err := interrupted.CreateJob(ctx, input); !errors.Is(err, snapshot.ErrStoreUnavailable) {
		t.Fatalf("job creation: %v", err)
	}
	job, err := s.CreateJob(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	id := job.SnapshotID
	rows := []snapshot.MemberRow{{SubjectToken: strings.Repeat("a", 64), SubjectKeyVersion: 1, SegmentIDs: []string{"seg-sports-fans"}}}
	for _, table := range []string{"dmp_membership_snapshot", "dmp_snapshot_import_batch"} {
		fault.write = table
		if _, err := interrupted.AppendRows(ctx, id, rows); !errors.Is(err, snapshot.ErrStoreUnavailable) {
			t.Fatalf("interrupted %s: %v", table, err)
		}
	}
	result, err := s.AppendRows(ctx, id, rows)
	if err != nil || result.IdempotentRows != 1 || result.StoredRows != 0 {
		t.Fatalf("retry duplicated membership: %+v %v", result, err)
	}
	for range 2 {
		if got, err := s.Verify(ctx, id); err != nil || got.Status != snapshot.StatusVerified {
			t.Fatalf("verify = %+v, %v", got, err)
		}
	}
	fault.write = ""
	for _, query := range []string{"FROM dmp_snapshot_publication", "ORDER BY subject_token ASC"} {
		fault.read = query
		if _, err := interrupted.Publish(ctx, id); !errors.Is(err, snapshot.ErrStoreUnavailable) {
			t.Fatalf("interrupted read %s: %v", query, err)
		}
	}
	fault.read = ""
	checkInterruptedPublication(t, s, interrupted, fault, id)
}

func checkInterruptedPublication(t *testing.T, s, interrupted *snapshot.Store, fault *interruptedConn, id string) {
	t.Helper()
	ctx := t.Context()
	for _, table := range []string{"dmp_snapshot_publication", "dmp_snapshot_import"} {
		fault.write = table
		if _, err := interrupted.Publish(ctx, id); !errors.Is(err, snapshot.ErrStoreUnavailable) {
			t.Fatalf("interrupted %s: %v", table, err)
		}
	}
	marker, err := s.PublicationOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteSnapshot(ctx, id); n != 0 || !errors.Is(err, snapshot.ErrPublished) {
		t.Fatalf("pending reconciliation removed %d rows: %v", n, err)
	}
	if got, err := s.Publish(ctx, id); err != nil || got.Status != snapshot.StatusPublished {
		t.Fatalf("reconciliation = %+v, %v", got, err)
	}
	latest, err := s.PublicationOf(ctx, id)
	if err != nil || !latest.PublishedAt.Equal(marker.PublishedAt) {
		t.Fatalf("publication marker changed: %+v, %v", latest, err)
	}
	fault.write = ""
	for _, table := range []string{"dmp_snapshot_import_batch", "dmp_membership_snapshot", "dmp_snapshot_purge"} {
		fault.read = table
		if jobs, err := interrupted.ListJobs(ctx); !errors.Is(err, snapshot.ErrStoreUnavailable) || len(jobs) != 0 {
			t.Errorf("partial inventory on %s failure: %+v, %v", table, jobs, err)
		}
		if _, err := interrupted.PurgedRows(ctx, id); !errors.Is(err, snapshot.ErrStoreUnavailable) {
			t.Errorf("purge totals on %s failure: %v", table, err)
		}
	}
}
