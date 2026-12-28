package retention_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/retention"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/revocation"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

type fakeSnapshots struct {
	jobs      []snapshot.Job
	current   map[string]string // provider|namespace -> snapshot id
	deleted   []string
	deleteErr error
}

func (f *fakeSnapshots) ListJobs(context.Context) ([]snapshot.Job, error) { return f.jobs, nil }

func (f *fakeSnapshots) CurrentPublication(_ context.Context, providerID, namespace string) (snapshot.Publication, error) {
	if id, ok := f.current[providerID+"|"+namespace]; ok {
		return snapshot.Publication{ProviderID: providerID, Namespace: namespace, SnapshotID: id}, nil
	}
	return snapshot.Publication{}, snapshot.ErrNoPublication
}

func (f *fakeSnapshots) DeleteSnapshot(_ context.Context, snapshotID string) (uint64, error) {
	if f.deleteErr != nil {
		return 0, f.deleteErr
	}
	f.deleted = append(f.deleted, snapshotID)
	return 2, nil
}

type fakeRevocations struct {
	statuses    []revocation.Status
	tokens      map[string][]revocation.Tombstone
	purged      []string
	appended    []revocation.Status
	purgeErrors map[string]error
	appendErr   error
	listErr     error
}

func (f *fakeRevocations) ListPendingPurges(context.Context, time.Time, int) ([]revocation.Status, error) {
	return f.statuses, f.listErr
}

func (f *fakeRevocations) TokensOf(_ context.Context, revocationID string) ([]revocation.Tombstone, error) {
	return f.tokens[revocationID], nil
}

func (f *fakeRevocations) PurgeSubject(_ context.Context, namespace, token string) (uint64, error) {
	f.purged = append(f.purged, namespace+"/"+token)
	if err := f.purgeErrors[token]; err != nil {
		return 0, err
	}
	return 1, nil
}

func (f *fakeRevocations) AppendStatus(_ context.Context, status revocation.Status) (revocation.Status, error) {
	f.appended = append(f.appended, status)
	return status, f.appendErr
}

func newWorker(t *testing.T, snapshots *fakeSnapshots, revocations *fakeRevocations, now time.Time) *retention.Worker {
	t.Helper()
	worker := retention.NewWorker(snapshots, revocations, retention.Policy{
		MembershipRetention: 90 * 24 * time.Hour,
		EventRetention:      365 * 24 * time.Hour,
		PhysicalDeleteGrace: 5 * time.Minute,
		PhysicalDeleteSLA:   30 * 24 * time.Hour,
	}, nil)
	worker.SetClockForTest(func() time.Time { return now })
	return worker
}

func TestRetentionDeletesExpiredSnapshotsButKeepsTheServingOne(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	snapshots := &fakeSnapshots{
		jobs: []snapshot.Job{
			{SnapshotID: "expired", ProviderID: "p", Namespace: "n", CreatedAt: now.Add(-100 * 24 * time.Hour), Status: snapshot.StatusPublished},
			{SnapshotID: "serving", ProviderID: "p", Namespace: "n", CreatedAt: now.Add(-100 * 24 * time.Hour), Status: snapshot.StatusPublished},
			{SnapshotID: "fresh", ProviderID: "p", Namespace: "n", CreatedAt: now.Add(-10 * 24 * time.Hour), Status: snapshot.StatusPublished},
		},
		current: map[string]string{"p|n": "serving"},
	}
	revocations := &fakeRevocations{}
	report, err := newWorker(t, snapshots, revocations, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(report.ExpiredSnapshots) != 1 || report.ExpiredSnapshots[0] != "expired" {
		t.Fatalf("unexpected expired snapshots: %+v", report)
	}
	if len(snapshots.deleted) != 1 || snapshots.deleted[0] != "expired" {
		t.Fatalf("serving or fresh snapshots were deleted: %+v", snapshots.deleted)
	}
	if len(report.Failures) != 1 {
		t.Fatalf("the still-serving expired snapshot must be reported: %+v", report.Failures)
	}
}

func TestRetentionPurgesRevokedSubjectsAndCompletesStatus(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	revocations := &fakeRevocations{
		statuses: []revocation.Status{{
			RevocationID: "rev-1", OnlineStatus: revocation.OnlineDenied,
			PhysicalDeleteStatus: revocation.DeletePending, UpdatedAt: now.Add(-time.Hour),
		}},
		tokens: map[string][]revocation.Tombstone{
			"rev-1": {{Namespace: "n", Token: "tok-a"}, {Namespace: "n", Token: "tok-b"}},
		},
	}
	report, err := newWorker(t, &fakeSnapshots{}, revocations, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if report.PurgedSubjects != 2 || len(revocations.purged) != 2 {
		t.Fatalf("expected two purged subjects: %+v", report)
	}
	if len(revocations.appended) != 1 || revocations.appended[0].PhysicalDeleteStatus != revocation.DeleteCompleted {
		t.Fatalf("physical deletion was not completed: %+v", revocations.appended)
	}
}

func TestRetentionRespectsGraceAndReportsFailures(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	snapshots := &fakeSnapshots{
		jobs: []snapshot.Job{{SnapshotID: "expired", ProviderID: "p", Namespace: "n",
			CreatedAt: now.Add(-200 * 24 * time.Hour), Status: snapshot.StatusPublished}},
		current:   map[string]string{},
		deleteErr: errors.New("mutation failed"),
	}
	revocations := &fakeRevocations{
		statuses: []revocation.Status{{
			RevocationID: "rev-grace", PhysicalDeleteStatus: revocation.DeletePending,
			UpdatedAt: now.Add(-time.Minute), // inside the grace window
		}},
	}
	report, err := newWorker(t, snapshots, revocations, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(revocations.purged) != 0 {
		t.Fatalf("grace window must delay purges: %+v", revocations.purged)
	}
	if len(report.Failures) != 1 {
		t.Fatalf("deletion failure must be reported: %+v", report.Failures)
	}
}

func TestRetentionFlagsSLABreach(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	revocations := &fakeRevocations{
		statuses: []revocation.Status{{
			RevocationID: "rev-old", PhysicalDeleteStatus: revocation.DeletePending,
			UpdatedAt: now.Add(-31 * 24 * time.Hour),
		}},
		tokens: map[string][]revocation.Tombstone{"rev-old": {{Namespace: "n", Token: "tok"}}},
	}
	report, err := newWorker(t, &fakeSnapshots{}, revocations, now).RunOnce(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if len(report.Failures) == 0 {
		t.Fatal("SLA breach must be reported")
	}
}

type fakeLocker struct {
	held   bool
	tokens []string
}

func (f *fakeLocker) TryAcquire(_ context.Context, _ string, _ time.Duration) (string, bool, error) {
	if f.held {
		return "", false, nil
	}
	f.held = true
	f.tokens = append(f.tokens, "lease")
	return "lease", true, nil
}

func (f *fakeLocker) Release(_ context.Context, _, _ string) error {
	f.held = false
	return nil
}

func TestRetentionSweepIsSerialisedByLease(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	revocations := &fakeRevocations{
		statuses: []revocation.Status{{
			RevocationID: "rev-lease", PhysicalDeleteStatus: revocation.DeletePending,
			UpdatedAt: now.Add(-time.Hour),
		}},
		tokens: map[string][]revocation.Tombstone{"rev-lease": {{Namespace: "n", Token: "tok"}}},
	}
	locker := &fakeLocker{}
	holder := newWorker(t, &fakeSnapshots{}, revocations, now).WithLocker(locker, "lease-key")
	report, err := holder.RunOnce(context.Background())
	if err != nil || report.Skipped {
		t.Fatalf("the lease holder must sweep: %v %+v", err, report)
	}
	if report.PurgedSubjects != 1 {
		t.Fatalf("expected the sweep to purge: %+v", report)
	}

	// While the lease is held, a second sweep is refused instead of running in
	// parallel.
	locker.held = true
	other := newWorker(t, &fakeSnapshots{}, revocations, now).WithLocker(locker, "lease-key")
	if _, err := other.RunOnce(context.Background()); !errors.Is(err, retention.ErrLeaderHeld) {
		t.Fatalf("second instance must be refused, got %v", err)
	}

	// After release the other instance takes over.
	locker.held = false
	if _, err := other.RunOnce(context.Background()); err != nil {
		t.Fatalf("lease handover failed: %v", err)
	}
}

func TestRetentionPurgeAccounting(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	tokens := []revocation.Tombstone{{Namespace: "n", Token: "a"}, {Namespace: "n", Token: "b"}}
	for _, tc := range []struct {
		name                    string
		age                     time.Duration
		tokens                  []revocation.Tombstone
		purgeErrors             map[string]error
		appendErr               error
		wantFailures            []string
		wantPending, wantPurged int
		wantAppends             int
	}{
		{name: "at grace cutoff", age: 5 * time.Minute, tokens: tokens, wantPurged: 2, wantAppends: 1},
		{name: "at SLA cutoff", age: 30 * 24 * time.Hour, tokens: tokens, wantPurged: 2, wantAppends: 1},
		{
			name: "missing tokens", age: time.Hour, wantPending: 1,
			wantFailures: []string{"tokens rev: " + revocation.ErrNotFound.Error()},
		},
		{
			name: "partial purge past SLA", age: 31 * 24 * time.Hour, tokens: tokens,
			purgeErrors: map[string]error{"a": errors.New("unavailable")}, wantPending: 1,
			wantFailures: []string{"revocation rev exceeded the physical-delete SLA", "purge rev: unavailable"},
		},
		{
			name: "completion failed", age: time.Hour, tokens: tokens, appendErr: errors.New("unavailable"),
			wantPending: 1, wantAppends: 1, wantFailures: []string{"status rev: unavailable"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeRevocations{
				statuses:    []revocation.Status{{RevocationID: "rev", PhysicalDeleteStatus: revocation.DeletePending, UpdatedAt: now.Add(-tc.age)}},
				tokens:      map[string][]revocation.Tombstone{"rev": tc.tokens},
				purgeErrors: tc.purgeErrors, appendErr: tc.appendErr,
			}
			report, err := newWorker(t, &fakeSnapshots{}, store, now).RunOnce(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := retention.Report{
				StartedAt: now, FinishedAt: now, ExpiredSnapshots: []string{},
				PendingPurges: tc.wantPending, PurgedSubjects: tc.wantPurged, Failures: tc.wantFailures,
			}
			if !reflect.DeepEqual(report, want) {
				t.Fatalf("report = %+v, want %+v", report, want)
			}
			wantAttempts := make([]string, 0, len(tc.tokens))
			for _, token := range tc.tokens {
				wantAttempts = append(wantAttempts, token.Namespace+"/"+token.Token)
			}
			if !slices.Equal(store.purged, wantAttempts) {
				t.Fatalf("purge attempts = %v", store.purged)
			}
			if len(store.appended) != tc.wantAppends {
				t.Fatalf("completion attempts = %v", store.appended)
			}
		})
	}
}

func TestRetentionListFailurePreservesSnapshotProgress(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-90 * 24 * time.Hour)
	snapshots := &fakeSnapshots{jobs: []snapshot.Job{
		{SnapshotID: "retired", CreatedAt: cutoff, Status: snapshot.StatusRetired},
		{SnapshotID: "expired", CreatedAt: cutoff},
		{SnapshotID: "fresh", CreatedAt: cutoff.Add(time.Nanosecond)},
	}}
	locker := &fakeLocker{}
	worker := newWorker(t, snapshots, &fakeRevocations{listErr: context.DeadlineExceeded}, now).WithLocker(locker, "key")
	report, err := worker.RunOnce(t.Context())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("list error = %v", err)
	}
	want := retention.Report{StartedAt: now, ExpiredSnapshots: []string{"expired"}, DeletedRows: 2}
	if !reflect.DeepEqual(report, want) || !reflect.DeepEqual(snapshots.deleted, want.ExpiredSnapshots) || locker.held {
		t.Fatalf("report = %+v, deleted = %v, lease held = %v", report, snapshots.deleted, locker.held)
	}
}

type interruptedSnapshots struct{ *fakeSnapshots }

func (s interruptedSnapshots) ListJobs(ctx context.Context) ([]snapshot.Job, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return s.jobs, nil
}

func (s interruptedSnapshots) CurrentPublication(context.Context, string, string) (snapshot.Publication, error) {
	return snapshot.Publication{}, context.DeadlineExceeded
}

func TestRetentionCutoffRecovery(t *testing.T) {
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	jobs := &fakeSnapshots{jobs: []snapshot.Job{
		{SnapshotID: "due", CreatedAt: cutoff},
		{SnapshotID: "fresh", CreatedAt: cutoff.Add(time.Nanosecond)},
		{SnapshotID: "retired", CreatedAt: cutoff, Status: snapshot.StatusRetired},
	}}
	rev := &fakeRevocations{statuses: []revocation.Status{{RevocationID: "r", UpdatedAt: cutoff, PhysicalDeleteStatus: revocation.DeletePending}},
		tokens: map[string][]revocation.Tombstone{"r": {{Namespace: "ns", Token: "x"}}}, appendErr: context.DeadlineExceeded}
	policy := retention.Policy{MembershipRetention: time.Hour, PhysicalDeleteGrace: time.Hour, PhysicalDeleteSLA: time.Hour}
	w := retention.NewWorker(interruptedSnapshots{jobs}, rev, policy, nil)
	w.SetClockForTest(func() time.Time { return now })
	r, err := w.RunOnce(t.Context())
	if err != nil || len(r.Failures) != 2 || r.PendingPurges != 1 || r.PurgedSubjects != 0 || len(jobs.deleted) != 0 || len(rev.appended) != 1 {
		t.Fatalf("interrupted: %+v %v", r, err)
	}
	rev.appendErr = nil
	w = retention.NewWorker(jobs, rev, w.Policy(), nil)
	w.SetClockForTest(func() time.Time { return now })
	r, err = w.RunOnce(t.Context())
	if err != nil || len(r.Failures) != 0 || r.PurgedSubjects != 1 || r.PendingPurges != 0 || r.DeletedRows != 2 || !slices.Equal(jobs.deleted, []string{"due"}) {
		t.Fatalf("snapshot recovery: %+v %v", r, err)
	}
	checkPurgeReplay(t, rev)
}

func checkPurgeReplay(t *testing.T, rev *fakeRevocations) {
	t.Helper()
	if !slices.Equal(rev.purged, []string{"ns/x", "ns/x"}) || len(rev.appended) != 2 || rev.appended[1].PhysicalDeleteStatus != revocation.DeleteCompleted {
		t.Fatalf("purge replay: %+v", rev)
	}
}

func TestRetentionCanceledSweep(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	lock := new(fakeLocker)
	w := retention.NewWorker(interruptedSnapshots{new(fakeSnapshots)}, nil, retention.Policy{}, nil).WithLocker(lock, "key")
	w.Run(ctx, 0)
	if lock.held || len(lock.tokens) != 1 {
		t.Fatalf("lease after cancellation: %+v", lock)
	}
}
