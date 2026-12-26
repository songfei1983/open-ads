package revocation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
)

func TestJournalImportsHistoryPreservesDeadlineAndRefusesLostWrites(t *testing.T) {
	address := os.Getenv("DMP_CLICKHOUSE_TEST_ADDR")
	if address == "" {
		t.Skip("DMP_CLICKHOUSE_TEST_ADDR is not set")
	}
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := control.OpenClickHouse(ctx, address, env("DMP_CLICKHOUSE_TEST_USER", "dmp_user"), env("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password"), env("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"))
	if err != nil {
		t.Fatal(err)
	}
	defer checkJournalClose(t, conn.Close)
	store := NewStore(conn, uuid.New())
	defer checkJournalClose(t, store.CloseJournal)
	received := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Millisecond)
	now := received
	store.now = func() time.Time { return now }
	request := Request{RevocationID: uuid.NewString(), Namespace: "history", Tokens: []TokenVersion{{Token: strings.Repeat("c", 64), KeyVersion: 1}}}
	status := recordPendingHistory(ctx, t, store, request, received, &now)
	dir := filepath.Join(t.TempDir(), "journal")
	if err := store.InitializeJournal(ctx, dir); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableJournal(ctx, dir); err != nil {
		t.Fatal(err)
	}
	entry := store.journal.entries[request.RevocationID]
	if !entry.ReceivedAt.Equal(received) {
		t.Fatal("history receipt changed")
	}
	if err := store.Record(ctx, request); err != nil {
		t.Fatalf("imported request cannot be retried: %v", err)
	}
	status.PhysicalDeleteStatus = DeleteCompleted
	if _, err := store.AppendStatus(ctx, status); err != nil {
		t.Fatal(err)
	}
	firstCompleted := *store.journal.entries[request.RevocationID].CompletedAt
	now = now.Add(time.Hour)
	if _, err := store.AppendStatus(ctx, status); err != nil {
		t.Fatal(err)
	}
	if !store.journal.entries[request.RevocationID].CompletedAt.Equal(firstCompleted) {
		t.Fatal("completion renewed")
	}
	checkBootstrapCompletion(ctx, t, store, request, firstCompleted)
	if err := store.EnableJournal(ctx, dir); err != nil {
		t.Fatal(err)
	}
	now = firstCompleted.Add(90 * 24 * time.Hour)
	checkExpiredHistory(ctx, t, store, request)
	checkOfflineJournal(ctx, t, store, request, dir)

}

func recordPendingHistory(ctx context.Context, t *testing.T, store *Store, request Request, received time.Time, now *time.Time) Status {
	t.Helper()
	if err := store.Record(ctx, request); err != nil {
		t.Fatal(err)
	}
	status := Status{RevocationID: request.RevocationID, OnlineStatus: OnlineDenied, PhysicalDeleteStatus: DeletePending}
	if _, err := store.AppendStatus(ctx, status); err != nil {
		t.Fatal(err)
	}
	*now = received.Add(2 * time.Hour)
	if _, err := store.AppendStatus(ctx, status); err != nil {
		t.Fatal(err)
	}
	pending, err := store.ListPendingPurges(ctx, received.Add(time.Minute), 10)
	if err != nil || len(pending) != 1 || !pending[0].UpdatedAt.Equal(received) {
		t.Fatalf("retry extended deadline: %+v, %v", pending, err)
	}
	return status
}

func checkBootstrapCompletion(ctx context.Context, t *testing.T, store *Store, request Request, firstCompleted time.Time) {
	t.Helper()
	if err := store.CloseJournal(); err != nil {
		t.Fatal(err)
	}
	store.journal = nil
	importedDir := filepath.Join(t.TempDir(), "imported")
	if err := store.InitializeJournal(ctx, importedDir); err != nil {
		t.Fatal(err)
	}
	imported, err := openJournal(importedDir, store.tenant.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	if imported.entries[request.RevocationID].CompletedAt == nil || !imported.entries[request.RevocationID].CompletedAt.Equal(firstCompleted) {
		t.Fatal("bootstrap changed first completion")
	}
	if err := imported.close(); err != nil {
		t.Fatal(err)
	}

}

func checkExpiredHistory(ctx context.Context, t *testing.T, store *Store, request Request) {
	t.Helper()
	if err := store.ExpireJournal(); err != nil {
		t.Fatal(err)
	}
	if len(store.journal.entries) != 0 {
		t.Fatal("completed journal did not expire")
	}
	if err := store.Record(ctx, request); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("historical ID renewed after expiry: %v", err)
	}
	changed := request
	changed.Tokens = []TokenVersion{{Token: strings.Repeat("d", 64), KeyVersion: 1}}
	if err := store.Record(ctx, changed); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("historical ID accepted new tokens: %v", err)
	}
	historicalTokens, err := store.TokensOf(ctx, request.RevocationID)
	if err != nil || len(historicalTokens) != 1 {
		t.Fatal("historical ID mutated")
	}
}
func checkOfflineJournal(ctx context.Context, t *testing.T, store *Store, request Request, dir string) {
	t.Helper()
	if err := os.Rename(dir, dir+"-offline"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("unavailable journal mount"), 0600); err != nil {
		t.Fatal(err)
	}
	newRequest := request
	newRequest.RevocationID = uuid.NewString()
	if err := store.Record(ctx, newRequest); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("lost journal write accepted: %v", err)
	}
	tokens, err := store.TokensOf(ctx, newRequest.RevocationID)
	if err != nil || len(tokens) != 0 {
		t.Fatalf("CH write happened before journal: %v", err)
	}
}
