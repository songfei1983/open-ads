package revocation_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/retention"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/revocation"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

func newStore(t *testing.T) *revocation.Store {
	t.Helper()
	addr := os.Getenv("DMP_CLICKHOUSE_TEST_ADDR")
	if addr == "" {
		t.Skip("DMP_CLICKHOUSE_TEST_ADDR is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := control.OpenClickHouse(ctx, addr,
		envOr("DMP_CLICKHOUSE_TEST_USER", "dmp_user"),
		envOr("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password"),
		envOr("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"))
	if err != nil {
		t.Fatalf("open clickhouse: %v", err)
	}
	store := revocation.NewStore(conn, uuid.New())
	t.Cleanup(func() { closeTestStore(t, conn.Close) })
	return store
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func TestRevocationTombstonesAndStatus(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	id, err := revocation.NewID()
	if err != nil {
		t.Fatalf("new id: %v", err)
	}
	token := strings.Repeat("ab", 32)
	request := revocation.Request{
		RevocationID: id, Namespace: "publisher-account-v1",
		Tokens:     []revocation.TokenVersion{{Token: token, KeyVersion: 1}, {Token: token, KeyVersion: 2}},
		ReasonCode: "user_request",
	}
	if err := request.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if err := store.Record(ctx, request); err != nil {
		t.Fatalf("record: %v", err)
	}

	checkTombstones(ctx, t, store, token)
	status, err := store.AppendStatus(ctx, revocation.Status{
		RevocationID: id, OnlineStatus: revocation.OnlineDenied,
		PhysicalDeleteStatus: revocation.DeletePending, CoveredKeyVersions: []uint16{1, 2},
		GateEpoch: 3, DrainedLookupCount: 1,
	})
	if err != nil {
		t.Fatalf("append status: %v", err)
	}
	if status.StatusVersion != 1 {
		t.Fatalf("unexpected status version: %+v", status)
	}
	due, err := store.ListPendingPurges(ctx, time.Now().Add(time.Second), 10)
	if err != nil || len(due) != 1 || due[0].RevocationID != id || due[0].StatusVersion != 1 {
		t.Fatalf("expected the original pending status: %+v, %v", due, err)
	}
	second, err := store.AppendStatus(ctx, revocation.Status{
		RevocationID: id, OnlineStatus: revocation.OnlineDenied,
		PhysicalDeleteStatus: revocation.DeleteCompleted, CoveredKeyVersions: []uint16{1, 2},
		GateEpoch: 3, DrainedLookupCount: 0,
	})
	if err != nil || second.StatusVersion != 2 {
		t.Fatalf("second status append: %v %+v", err, second)
	}

	due, err = store.ListPendingPurges(ctx, time.Now().Add(time.Second), 10)
	if err != nil || len(due) != 0 {
		t.Fatalf("completed status should hide previous pending status: %+v, %v", due, err)
	}

	checkCompletedStatus(ctx, t, store, id)

}

func TestRevocationRejectsRawIdentity(t *testing.T) {
	request := revocation.Request{Namespace: "ns", Tokens: []revocation.TokenVersion{{Token: "alice@example.com", KeyVersion: 1}}}
	if err := request.Validate(); !errors.Is(err, revocation.ErrInvalidRequest) {
		t.Fatalf("raw identity must be rejected, got %v", err)
	}
}

func TestRetentionPurgesTombstoneWithoutStatus(t *testing.T) {
	if os.Getenv("DMP_CLICKHOUSE_TEST_ADDR") == "" {
		t.Skip("DMP_CLICKHOUSE_TEST_ADDR is not set")
	}
	ctx := context.Background()
	token := strings.Repeat("9a", 32)

	// Seed membership and event rows for the subject through a dedicated tenant
	// connection so the purge has something to remove.
	tenant := uuid.New()
	conn, err := control.OpenClickHouse(ctx, os.Getenv("DMP_CLICKHOUSE_TEST_ADDR"),
		envOr("DMP_CLICKHOUSE_TEST_USER", "dmp_user"),
		envOr("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password"),
		envOr("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"))
	if err != nil {
		t.Fatalf("open clickhouse: %v", err)
	}
	t.Cleanup(func() { closeTestStore(t, conn.Close) })
	purgeStore := revocation.NewStore(conn, tenant)
	snapshotID := uuid.New()
	if err := conn.Exec(ctx, `INSERT INTO dmp_membership_snapshot
		(tenant_id, provider_id, namespace, snapshot_id, snapshot_month, subject_token,
		 subject_token_key_version, segment_id, ingested_at)
		VALUES (?, 'p', 'n', ?, toStartOfMonth(now()), ?, 1, 'seg', now64(3))`, tenant, snapshotID, token); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	if err := conn.Exec(ctx, `INSERT INTO dmp_event
		(tenant_id, event_date, event_id, event_type, provider_id, namespace, subject_token, segment_id, occurred_at, ingested_at, schema_version)
		VALUES (?, today(), ?, 'impression', 'p', 'n', ?, 'seg', now64(3), now64(3), 1)`, tenant, uuid.New(), token); err != nil {
		t.Fatalf("seed event: %v", err)
	}
	if remaining, err := purgeStore.TokenCounts(ctx, "n", token); err != nil || remaining != 2 {
		t.Fatalf("expected two subject rows before purge: %v %d", err, remaining)
	}

	id := uuid.NewString()
	// The tombstone committed, but the initial status write did not.
	if err := purgeStore.Record(ctx, revocation.Request{
		RevocationID: id, Namespace: "n", Tokens: []revocation.TokenVersion{{Token: token, KeyVersion: 1}},
	}); err != nil {
		t.Fatalf("record tombstone: %v", err)
	}
	worker := retention.NewWorker(snapshot.NewStore(conn, control.NewClickHouseStore(conn, tenant), tenant),
		purgeStore, retention.Policy{PhysicalDeleteSLA: time.Hour}, nil)
	report, err := worker.RunOnce(ctx)
	if err != nil || report.PurgedSubjects != 1 {
		t.Fatalf("sweep orphaned tombstone: %+v, %v", report, err)
	}
	checkRecoveredStatus(ctx, t, purgeStore, id)
	report, err = worker.RunOnce(ctx)
	if err != nil || report.PurgedSubjects != 0 {
		t.Fatalf("already completed tombstone selected again: %+v, %v", report, err)
	}
	if remaining, err := purgeStore.TokenCounts(ctx, "n", token); err != nil || remaining != 0 {
		t.Fatalf("subject rows survived the purge: %v %d", err, remaining)
	}
}

func closeTestStore(t testing.TB, closeStore func() error) {
	t.Helper()
	if err := closeStore(); err != nil {
		t.Errorf("close test store: %v", err)
	}
}

func checkTombstones(ctx context.Context, t *testing.T, store *revocation.Store, token string) {
	t.Helper()
	tombstones, err := store.Tombstones(ctx)
	if err != nil {
		t.Fatalf("tombstones: %v", err)
	}
	var found int
	for _, tombstone := range tombstones {
		if tombstone.Token == token && tombstone.Namespace == "publisher-account-v1" {
			found++
		}
	}
	if found != 2 {
		t.Fatalf("expected two tombstones, found %d", found)
	}

}

func checkCompletedStatus(ctx context.Context, t *testing.T, store *revocation.Store, id string) {
	t.Helper()
	latest, err := store.LatestStatus(ctx, id)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if latest.PhysicalDeleteStatus != revocation.DeleteCompleted || latest.StatusVersion != 2 {
		t.Fatalf("latest status is not the newest: %+v", latest)
	}

	statuses, err := store.ListStatuses(ctx, 10)
	if err != nil || len(statuses) == 0 {
		t.Fatalf("list statuses: %v %+v", err, statuses)
	}

	if _, err := store.LatestStatus(ctx, "01a17d00-0000-7000-8000-0000000000aa"); !errors.Is(err, revocation.ErrNotFound) {
		t.Fatalf("unknown revocation must be ErrNotFound, got %v", err)
	}
}

func checkRecoveredStatus(ctx context.Context, t *testing.T, purgeStore *revocation.Store, id string) {
	t.Helper()
	status, err := purgeStore.LatestStatus(ctx, id)
	if err != nil || status.PhysicalDeleteStatus != revocation.DeleteCompleted ||
		len(status.CoveredKeyVersions) != 1 || status.CoveredKeyVersions[0] != 1 {
		t.Fatalf("recovered status: %+v, %v", status, err)
	}
	late, err := purgeStore.AppendStatus(ctx, revocation.Status{
		RevocationID: id, PhysicalDeleteStatus: revocation.DeletePending,
	})
	if err != nil || late.PhysicalDeleteStatus != revocation.DeleteCompleted {
		t.Fatalf("late initial status regressed deletion: %+v, %v", late, err)
	}

}
