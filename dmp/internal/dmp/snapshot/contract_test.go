package snapshot_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

func TestImportRejectedBeforePersistence(t *testing.T) {
	s := new(snapshot.Store)
	ctx := t.Context()
	valid := snapshot.CreateJobInput{ProviderID: "provider", Namespace: "ns", SourceVersion: "v1", SchemaVersion: 1, ExpectedRows: 1}
	for name, change := range map[string]func(*snapshot.CreateJobInput){
		"blank provider": func(i *snapshot.CreateJobInput) { i.ProviderID = " " },
		"missing schema": func(i *snapshot.CreateJobInput) { i.SchemaVersion = 0 },
		"source path":    func(i *snapshot.CreateJobInput) { i.SourceVersion = "../version" },
		"empty feed":     func(i *snapshot.CreateJobInput) { i.ExpectedRows = 0 },
		"short checksum": func(i *snapshot.CreateJobInput) { i.ExpectedChecksum = "ff" },
	} {
		i := valid
		change(&i)
		if got, err := s.CreateJob(ctx, i); !errors.Is(err, snapshot.ErrInvalidImport) || got.SnapshotID != "" {
			t.Errorf("%s = %+v, %v", name, got, err)
		}
	}
	for _, n := range []int{0, snapshot.MaxBatchRows + 1} {
		if _, err := s.AppendRows(ctx, "invalid", make([]snapshot.MemberRow, n)); !errors.Is(err, snapshot.ErrInvalidImport) {
			t.Errorf("batch %d = %v", n, err)
		}
	}
	if (snapshot.Job{}).DuplicateRate() != 0 {
		t.Error("empty import has a nonzero duplicate rate")
	}
}

func TestMemberSegmentLimits(t *testing.T) {
	token := strings.Repeat("a", 64)
	ids := make([]string, 64)
	for i := range ids {
		ids[i] = fmt.Sprintf(" seg-%d ", i)
	}
	row := snapshot.MemberRow{SubjectToken: token, SubjectKeyVersion: 1, SegmentIDs: ids}
	if err := row.Validate(); err != nil || row.SegmentIDs[63] != "seg-63" {
		t.Fatalf("maximum segments = %v, %v", row.SegmentIDs, err)
	}
	for _, bad := range []snapshot.MemberRow{
		{SubjectToken: token, SegmentIDs: ids},
		{SubjectToken: token, SubjectKeyVersion: 1},
		{SubjectToken: token, SubjectKeyVersion: 1, SegmentIDs: append(ids, "extra")},
		{SubjectToken: token, SubjectKeyVersion: 1, SegmentIDs: []string{" "}},
		{SubjectToken: token, SubjectKeyVersion: 1, SegmentIDs: []string{"id", " id "}},
	} {
		if err := bad.Validate(); !errors.Is(err, snapshot.ErrInvalidImport) {
			t.Errorf("accepted invalid membership: %v", err)
		}
	}
}

func TestResolveRejectsInvalidSelection(t *testing.T) {
	s := new(snapshot.Store)
	token := strings.Repeat("a", 64)
	for _, in := range []snapshot.ResolveInput{
		{SubjectToken: token},
		{Namespace: "ns", SubjectToken: "raw@example.test"},
		{Namespace: "ns", SubjectToken: token, MaxSegments: -1},
		{Namespace: "ns", SubjectToken: token, MaxSegments: snapshot.MaxResolveSegments + 1},
		{Namespace: "ns", SubjectToken: token, SnapshotID: "bad"},
	} {
		if got, err := s.Resolve(t.Context(), in); !errors.Is(err, snapshot.ErrInvalidImport) || len(got.Segments) != 0 {
			t.Errorf("invalid selection = %+v, %v", got, err)
		}
	}
}

func TestSnapshotMissingJobContract(t *testing.T) {
	s := new(snapshot.Store)
	ctx := t.Context()
	_, get := s.GetJob(ctx, "bad")
	_, verify := s.Verify(ctx, "bad")
	_, publish := s.Publish(ctx, "bad")
	_, publication := s.PublicationOf(ctx, "bad")
	_, remove := s.DeleteSnapshot(ctx, "bad")
	_, cutoff := s.CreatedBefore(ctx, "bad", time.Now())
	_, _, checksum := s.ChecksumOf(ctx, "bad")
	_, appendErr := s.AppendRows(ctx, "bad", []snapshot.MemberRow{{}})
	for op, err := range map[string]error{"read": get, "verify": verify, "publish": publish, "publication": publication, "delete": remove, "cutoff": cutoff, "checksum": checksum, "append": appendErr} {
		if !errors.Is(err, snapshot.ErrJobNotFound) {
			t.Errorf("%s: %v", op, err)
		}
	}
}

func TestPublicationInventoryAndRetention(t *testing.T) {
	s, defs, _ := newIntegrationStore(t)
	seedDefinitions(t, defs)
	ctx := t.Context()
	job := publishReplacement(ctx, t, s, strings.Repeat("a", 64))
	replayed, err := s.Publish(ctx, job.SnapshotID)
	if err != nil || replayed.Status != snapshot.StatusPublished {
		t.Fatalf("publish replay = %+v, %v", replayed, err)
	}
	jobs, err := s.ListJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].SnapshotID != job.SnapshotID || jobs[0].Status != snapshot.StatusPublished || jobs[0].StoredRows != 1 {
		t.Fatalf("latest job = %+v, %v", jobs, err)
	}
	checkRetentionBoundary(t, s, jobs[0])
	if n, err := s.DeleteSnapshot(ctx, job.SnapshotID); n != 0 || !errors.Is(err, snapshot.ErrPublished) {
		t.Fatalf("deleted published snapshot: %d, %v", n, err)
	}
	pubs, err := s.ListCurrentPublications(ctx)
	if err != nil || len(pubs) != 1 || pubs[0].SnapshotID != job.SnapshotID {
		t.Fatalf("current publications = %+v, %v", pubs, err)
	}
	checkForeignInventory(t, job.SnapshotID)
}

func checkForeignInventory(t *testing.T, id string) {
	t.Helper()
	ctx := t.Context()
	other, _, _ := newIntegrationStore(t)
	if _, err := other.GetJob(ctx, id); !errors.Is(err, snapshot.ErrJobNotFound) {
		t.Errorf("foreign job: %v", err)
	}
	if rows, err := other.ListJobs(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("foreign jobs = %+v, %v", rows, err)
	}
	if rows, err := other.ListCurrentPublications(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("foreign publications = %+v, %v", rows, err)
	}
}

func TestSnapshotUnavailableOnCancellation(t *testing.T) {
	s, _, _ := newIntegrationStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	const id = "018f7a3b-2c9d-7e1f-a3b4-c5d6e7f89010"
	_, jobs := s.ListJobs(ctx)
	_, pubs := s.ListCurrentPublications(ctx)
	_, get := s.GetJob(ctx, id)
	_, rows := s.Rows(ctx, id)
	_, current := s.CurrentPublication(ctx, "provider", "ns")
	_, pinned := s.PublicationOf(ctx, id)
	for op, err := range map[string]error{"jobs": jobs, "publications": pubs, "get": get, "rows": rows, "current": current, "pinned": pinned} {
		if !errors.Is(err, snapshot.ErrStoreUnavailable) {
			t.Errorf("%s: want unavailable, got %v", op, err)
		}
	}
}

func TestInactiveImportReferences(t *testing.T) {
	s, defs, _ := newIntegrationStore(t)
	seedDefinitions(t, defs)
	for _, in := range []snapshot.CreateJobInput{
		{ProviderID: "missing", Namespace: "publisher-account-v1", SchemaVersion: 1, SourceVersion: "feed", ExpectedRows: 1},
		{ProviderID: "dmp-provider-01", Namespace: "missing", SchemaVersion: 1, SourceVersion: "feed", ExpectedRows: 1},
	} {
		if _, err := s.CreateJob(t.Context(), in); !errors.Is(err, snapshot.ErrInvalidImport) {
			t.Errorf("missing definition %+v: %v", in, err)
		}
	}
	if jobs, err := s.ListJobs(t.Context()); err != nil || len(jobs) != 0 {
		t.Fatalf("invalid imports persisted: %+v, %v", jobs, err)
	}
}

func TestResolveWithoutServingIdentity(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s, _, _ := newIntegrationStore(t)
	in := snapshot.ResolveInput{Namespace: "ns", SubjectToken: strings.Repeat("a", 64)}
	if _, err := s.Resolve(ctx, in); !errors.Is(err, snapshot.ErrNoPublication) {
		t.Errorf("unspecified provider: %v", err)
	}
	in.ProviderID = "provider"
	if _, err := s.Resolve(ctx, in); !errors.Is(err, snapshot.ErrStoreUnavailable) {
		t.Errorf("canceled lookup: %v", err)
	}
}

func checkRetentionBoundary(t *testing.T, s *snapshot.Store, job snapshot.Job) {
	t.Helper()
	ctx := t.Context()
	for _, delta := range []time.Duration{-time.Second, 0, time.Second} {
		before, err := s.CreatedBefore(ctx, job.SnapshotID, job.CreatedAt.Add(delta))
		if err != nil || before != (delta > 0) {
			t.Errorf("cutoff %s = %t, %v", delta, before, err)
		}
	}
}
