package revocation

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
)

func recoveryRequest(t *testing.T) Request {
	t.Helper()
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	return Request{RevocationID: id, Namespace: "privacy", Tokens: []TokenVersion{{strings.Repeat("b", 64), 1}, {strings.Repeat("a", 64), 2}, {strings.Repeat("a", 64), 1}}}
}

func TestRejectInvalidRevocationsBeforeStorage(t *testing.T) {
	s := NewStore(nil, uuid.New())
	r := recoveryRequest(t)
	token := r.Tokens[0]
	for _, bad := range []Request{
		{Tokens: r.Tokens}, {Namespace: r.Namespace}, {Namespace: r.Namespace, Tokens: make([]TokenVersion, 101)},
		{Namespace: r.Namespace, Tokens: []TokenVersion{{Token: "raw-identity", KeyVersion: 1}}},
		{Namespace: r.Namespace, Tokens: []TokenVersion{{Token: token.Token}}},
		{Namespace: r.Namespace, Tokens: []TokenVersion{token, token}},
		{Namespace: r.Namespace, Tokens: r.Tokens, RevocationID: "bad"},
		{Namespace: r.Namespace, Tokens: r.Tokens},
	} {
		if err := s.Record(t.Context(), bad); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("invalid request: %v", err)
		}
	}
	_, a := s.AppendStatus(t.Context(), Status{})
	_, b := s.LatestStatus(t.Context(), "bad")
	_, c := s.TokensOf(t.Context(), "bad")
	for _, err := range []error{a, b, c} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("invalid status ID: %v", err)
		}
	}
}

func offlineStore(t *testing.T) *Store {
	t.Helper()
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{"localhost:9000"}, DialContext: func(context.Context, string) (net.Conn, error) { return nil, net.ErrClosed }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkJournalClose(t, conn.Close) })
	return NewStore(conn, uuid.New())
}

func TestOfflineRevocationFailsClosed(t *testing.T) {
	s := offlineStore(t)
	ctx := t.Context()
	r := recoveryRequest(t)
	token := r.Tokens[0].Token
	_, a := s.AppendStatus(ctx, Status{RevocationID: r.RevocationID})
	_, b := s.ListStatuses(ctx, 0)
	_, c := s.ListPendingPurges(ctx, time.Now(), 0)
	_, d := s.Tombstones(ctx)
	_, e := s.TokenCounts(ctx, r.Namespace, token)
	_, f := s.PurgeSubject(ctx, r.Namespace, token)
	dir := filepath.Join(t.TempDir(), "incomplete")
	for _, err := range []error{a, b, c, d, e, f, s.Record(ctx, r)} {
		if !errors.Is(err, ErrStoreUnavailable) {
			t.Errorf("expected unavailable: %v", err)
		}
	}
	if err := s.InitializeJournal(ctx, dir); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("bootstrap error: %v", err)
	}
	if err := s.EnableJournal(ctx, dir); err == nil {
		t.Fatal("partial bootstrap accepted")
	}
}

func TestReplayFailureReleasesLock(t *testing.T) {
	s := offlineStore(t)
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "journal")
	j, err := openJournal(dir, s.tenant.String(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err = j.finishInitialization(); err != nil {
		t.Fatal(err)
	}
	checkJournalClose(t, j.close)
	if err = s.EnableJournal(ctx, dir); err != nil {
		t.Fatal(err)
	}
	r := recoveryRequest(t)
	if err = s.Record(ctx, r); !errors.Is(err, ErrStoreUnavailable) || len(s.journal.entries) != 0 {
		t.Fatalf("history check failed open: %v", err)
	}
	if _, err = s.journal.record(r, time.Now()); err != nil {
		t.Fatal(err)
	}
	checkJournalClose(t, s.CloseJournal)
	retry := NewStore(s.conn, s.tenant)
	for range 2 {
		if err = retry.EnableJournal(ctx, dir); !errors.Is(err, ErrStoreUnavailable) || retry.journal != nil {
			t.Fatalf("replay or writer lock: %v", err)
		}
	}
}

func TestJournalRetryAfterDirectoryLoss(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	tenant := uuid.NewString()
	j, err := openJournal(dir, tenant, true)
	if err != nil {
		t.Fatal(err)
	}
	defer checkJournalClose(t, j.close)
	if err = j.finishInitialization(); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	r := recoveryRequest(t)
	effective := now.In(time.FixedZone("local", 3600))
	r.EffectiveAt = &effective
	if _, err = j.record(r, now); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(r.Tokens)
	r.EffectiveAt = &now
	retry, err := j.record(r, now.Add(time.Hour))
	if err != nil || !retry.ReceivedAt.Equal(now) {
		t.Fatalf("canonical replay: %v", err)
	}
	if err = j.complete(r.RevocationID, now); err != nil {
		t.Fatal(err)
	}
	checkUnavailableDirectory(t, j, r, now)
}
func checkUnavailableDirectory(t *testing.T, j *journal, r Request, now time.Time) {
	t.Helper()
	dir := j.dir
	var err error
	if err = os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if _, err = j.record(recoveryRequest(t), now); err == nil {
		t.Fatal("accepted unsaved request")
	}
	if _, err = j.record(r, now); err == nil {
		t.Fatal("acknowledged undurable retry")
	}
	expiry := now.Add(90 * 24 * time.Hour)
	if err = j.expire(expiry); err == nil || len(j.entries) != 1 || j.entries[r.RevocationID].CompletedAt == nil {
		t.Fatalf("lost completion: %v", err)
	}
	if err = os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	if err = j.expire(expiry); err != nil || len(j.entries) != 0 {
		t.Fatalf("expiry retry: %v", err)
	}
}

func TestRecoveryRejectsInvalidCompletionOrder(t *testing.T) {
	s := NewStore(nil, uuid.New())
	dir := filepath.Join(t.TempDir(), "journal")
	j, err := openJournal(dir, s.tenant.String(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err = j.finishInitialization(); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r := recoveryRequest(t)
	if _, err = j.record(r, now); err != nil {
		t.Fatal(err)
	}
	if err = j.complete(r.RevocationID, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	checkJournalClose(t, j.close)
	if err = s.EnableJournal(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "invalid journal entry") {
		t.Fatalf("out-of-order completion: %v", err)
	}
}
