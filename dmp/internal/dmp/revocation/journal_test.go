package revocation

import (
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournalDurabilityConflictAndExpiry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	tenant := uuid.NewString()
	j, err := openJournal(dir, tenant, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.finishInitialization(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { checkJournalClose(t, j.close) })
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	request := Request{RevocationID: uuid.NewString(), Namespace: "test", Tokens: []TokenVersion{{Token: strings.Repeat("a", 64), KeyVersion: 1}}}
	first, err := j.record(request, start)
	if err != nil {
		t.Fatal(err)
	}
	checkJournalClose(t, j.close)
	j, err = openJournal(dir, tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := j.record(request, start.Add(time.Hour))
	if err != nil || !retry.ReceivedAt.Equal(first.ReceivedAt) {
		t.Fatalf("retry time changed: %v", err)
	}
	request.ReasonCode = "conflict"
	if _, err := j.record(request, start); err == nil {
		t.Fatal("conflicting ID accepted")
	}
	if err := j.expire(start.Add(365 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(j.entries) != 1 {
		t.Fatal("pending request expired")
	}
	verifyExpiryBoundary(t, j, first.Request.RevocationID, start.Add(time.Hour))
	checkJournalClose(t, j.close)
	j, err = openJournal(dir, tenant, false)
	if err != nil || len(j.entries) != 0 {
		t.Fatalf("expiry not durable: %v", err)
	}
}

func TestJournalRejectsMissingCorruptWrongTenantAndPublicFiles(t *testing.T) {
	for _, kind := range []string{"missing", "corrupt", "tenant", "permissions", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			tenant := uuid.NewString()
			j, err := openJournal(dir, tenant, true)
			if err != nil {
				t.Fatal(err)
			}
			if err := j.finishInitialization(); err != nil {
				t.Fatal(err)
			}
			checkJournalClose(t, j.close)
			tenant = damageJournal(t, dir, tenant, kind)
			if _, err := openJournal(dir, tenant, false); err == nil {
				t.Fatal("unsafe recovery journal accepted")
			}
		})
	}
}

func TestJournalRequiresExplicitInitializationAndSingleWriter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	tenant := uuid.NewString()
	if _, err := openJournal(dir, tenant, false); err == nil {
		t.Fatal("missing entire journal initialized automatically")
	}
	j, err := openJournal(dir, tenant, true)
	if err != nil {
		t.Fatal(err)
	}
	defer checkJournalClose(t, j.close)
	if err := j.finishInitialization(); err != nil {
		t.Fatal(err)
	}
	if other, err := openJournal(dir, tenant, false); err == nil {
		checkJournalClose(t, other.close)
		t.Fatal("second writer accepted")
	}
}

func TestClosedJournalCannotOverwriteNewWriter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	tenant := uuid.NewString()
	old, err := openJournal(dir, tenant, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.finishInitialization(); err != nil {
		t.Fatal(err)
	}
	if err := old.close(); err != nil {
		t.Fatal(err)
	}
	current, err := openJournal(dir, tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	defer checkJournalClose(t, current.close)
	request := Request{RevocationID: uuid.NewString(), Namespace: "test", Tokens: []TokenVersion{{Token: strings.Repeat("b", 64), KeyVersion: 1}}}
	if _, err := current.record(request, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := old.record(request, time.Now()); err == nil {
		t.Fatal("closed writer saved inventory")
	}
	if err := old.complete(request.RevocationID, time.Now()); err == nil {
		t.Fatal("closed writer completed")
	}
	if err := old.expire(time.Now().Add(365 * 24 * time.Hour)); err == nil {
		t.Fatal("closed writer expired inventory")
	}
}

func checkJournalClose(t *testing.T, closeFn func() error) {
	t.Helper()
	if err := closeFn(); err != nil {
		t.Errorf("close journal resource: %v", err)
	}
}

func verifyExpiryBoundary(t *testing.T, j *journal, id string, completed time.Time) {
	t.Helper()

	if err := j.complete(id, completed); err != nil {
		t.Fatal(err)
	}
	if err := j.complete(id, completed.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := j.expire(completed.Add(90*24*time.Hour - time.Nanosecond)); err != nil {
		t.Fatal(err)
	}
	if len(j.entries) != 1 {
		t.Fatal("expired before first-completion boundary")
	}
	if err := j.expire(completed.Add(90 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}

}

func damageJournal(t *testing.T, dir, tenant, kind string) string {
	t.Helper()
	file := filepath.Join(dir, "journal.json")
	switch kind {
	case "missing":
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	case "corrupt":
		if err := os.WriteFile(file, []byte(`{"payload":{},"sha256":"bad"}`), 0600); err != nil {
			t.Fatal(err)
		}
	case "tenant":
		tenant = uuid.NewString()
	case "permissions":
		if err := os.Chmod(file, 0644); err != nil {
			t.Fatal(err)
		}
	case "symlink":
		other := filepath.Join(t.TempDir(), "other")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(other, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, file); err != nil {
			t.Fatal(err)
		}
	}
	return tenant
}
