package revocation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// journal is a single-writer, independently mounted recovery record. Atomic
// replacement keeps each acknowledged inventory durable. shortcut: capped at
// 64 MiB for the shared sandbox; use an external durable log before scaling it.
type journal struct {
	mu      sync.Mutex
	lock    *os.File
	closed  bool
	dir     string
	tenant  string
	entries map[string]journalEntry
}
type journalEntry struct {
	Request     Request    `json:"request"`
	ReceivedAt  time.Time  `json:"received_at"`
	CompletedAt *time.Time `json:"first_physical_completion,omitempty"`
}
type journalPayload struct {
	Version int                     `json:"version"`
	Tenant  string                  `json:"tenant"`
	Entries map[string]journalEntry `json:"entries"`
}
type journalFile struct {
	Payload json.RawMessage `json:"payload"`
	SHA256  string          `json:"sha256"`
}

func openJournal(dir, tenant string, initialize bool) (*journal, error) {
	j := &journal{dir: dir, tenant: tenant, entries: map[string]journalEntry{}}
	if err := prepareJournalDirectory(dir, initialize); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "writer.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		finishResource("close journal lock", lock.Close)
		return nil, fmt.Errorf("revocation journal already has a writer: %w", err)
	}
	j.lock = lock
	if initialize {
		if err = j.save(); err == nil {
			err = syncDirectory(filepath.Dir(dir))
		}
	} else {
		err = j.load()
	}
	if err != nil {
		finishResource("close journal", j.close)
		return nil, err
	}
	return j, nil
}

func prepareJournalDirectory(dir string, initialize bool) error {
	if initialize {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "initializing"), []byte("initializing\n"), 0600); err != nil {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("journal directory must be private and not a symlink")
	}
	if !initialize {
		if _, err := os.Lstat(filepath.Join(dir, "initializing")); !os.IsNotExist(err) {
			return fmt.Errorf("journal initialization is incomplete")
		}
	}
	return nil
}

func (j *journal) load() error {
	path := filepath.Join(j.dir, "journal.json")
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 64<<20 {
		return fmt.Errorf("invalid journal file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var file journalFile
	if err = json.Unmarshal(raw, &file); err != nil {
		return err
	}
	digest := sha256.Sum256(file.Payload)
	if hex.EncodeToString(digest[:]) != file.SHA256 {
		return fmt.Errorf("journal checksum mismatch")
	}
	var data journalPayload
	if err = json.Unmarshal(file.Payload, &data); err != nil {
		return err
	}
	if data.Version != 1 || data.Tenant != j.tenant || data.Entries == nil {
		return fmt.Errorf("journal identity mismatch")
	}
	if err := validateEntries(data.Entries); err != nil {
		return err
	}
	j.entries = data.Entries
	return nil
}

func validateEntries(entries map[string]journalEntry) error {
	for id, entry := range entries {
		request := entry.Request
		parsed, parseErr := uuid.Parse(id)
		if parseErr != nil || id != parsed.String() || id != request.RevocationID || request.Validate() != nil || entry.ReceivedAt.IsZero() || (entry.CompletedAt != nil && entry.CompletedAt.Before(entry.ReceivedAt)) {
			return fmt.Errorf("invalid journal entry")
		}
	}
	return nil
}

func (j *journal) save() error {
	payload, err := json.Marshal(journalPayload{Version: 1, Tenant: j.tenant, Entries: j.entries})
	if err != nil {
		return err
	}
	digest := sha256.Sum256(payload)
	raw, err := json.Marshal(journalFile{Payload: payload, SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		return err
	}
	if len(raw) > 64<<20 {
		return fmt.Errorf("journal capacity exceeded")
	}
	file, err := os.CreateTemp(j.dir, ".journal-")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(file.Name()); err != nil && !os.IsNotExist(err) {
			slog.Warn("remove journal temporary file", "error", err)
		}
	}()
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(file.Name(), filepath.Join(j.dir, "journal.json")); err != nil {
		return err
	}
	return syncDirectory(j.dir)
}

func canonicalRequest(request Request) Request {
	request.Tokens = slices.Clone(request.Tokens)
	slices.SortFunc(request.Tokens, func(a, b TokenVersion) int {
		if a.Token < b.Token {
			return -1
		}
		if a.Token > b.Token {
			return 1
		}
		return int(a.KeyVersion) - int(b.KeyVersion)
	})
	if request.EffectiveAt != nil {
		value := request.EffectiveAt.UTC()
		request.EffectiveAt = &value
	}
	return request
}
func (j *journal) record(request Request, now time.Time, historyCheck ...func() error) (journalEntry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return journalEntry{}, fmt.Errorf("journal writer closed")
	}
	request = canonicalRequest(request)
	if old, ok := j.entries[request.RevocationID]; ok {
		a, err := json.Marshal(old.Request)
		if err != nil {
			return journalEntry{}, fmt.Errorf("encode recorded revocation: %w", err)
		}
		b, err := json.Marshal(request)
		if err != nil {
			return journalEntry{}, fmt.Errorf("encode retried revocation: %w", err)
		}
		if !bytes.Equal(a, b) {
			return journalEntry{}, fmt.Errorf("%w: revocation ID content conflict", ErrInvalidRequest)
		}
		// Retry the directory sync even if a preceding rename succeeded but sync failed.
		if err := j.save(); err != nil {
			return journalEntry{}, err
		}
		return old, nil
	}
	for _, check := range historyCheck {
		if err := check(); err != nil {
			return journalEntry{}, err
		}
	}
	entry := journalEntry{Request: request, ReceivedAt: now.UTC()}
	j.entries[request.RevocationID] = entry
	if err := j.save(); err != nil {
		delete(j.entries, request.RevocationID)
		return journalEntry{}, err
	}
	return entry, nil
}
func (j *journal) complete(id string, now time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return fmt.Errorf("journal writer closed")
	}
	entry, ok := j.entries[id]
	if !ok {
		return nil
	}
	if entry.CompletedAt == nil {
		value := now.UTC()
		entry.CompletedAt = &value
		j.entries[id] = entry
	}
	return j.save()
}
func (j *journal) expire(now time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return fmt.Errorf("journal writer closed")
	}
	original := j.entries
	next := make(map[string]journalEntry, len(original))
	for id, entry := range original {
		if entry.CompletedAt == nil || now.Before(entry.CompletedAt.Add(90*24*time.Hour)) {
			next[id] = entry
		}
	}
	if len(next) == len(original) {
		return nil
	}
	j.entries = next
	if err := j.save(); err != nil {
		j.entries = original
		return err
	}
	return nil
}

// EnableJournal validates and replays independent revocation facts before the
// deny gate becomes ready. A restored completed entry is physically purged
// again: an older backup may have resurrected its membership or event rows.
func (s *Store) EnableJournal(ctx context.Context, dir string) error {
	j, err := openJournal(dir, s.tenant.String(), false)
	if err != nil {
		return fmt.Errorf("open revocation journal: %w", err)
	}
	success := false
	defer func() {
		if !success {
			finishResource("close journal", j.close)
		}
	}()
	if err = j.expire(s.now()); err != nil {
		return err
	}
	for _, entry := range j.entries {
		if err = s.recordAt(ctx, entry.Request, entry.ReceivedAt); err != nil {
			return err
		}
		if entry.CompletedAt != nil {
			for _, token := range entry.Request.Tokens {
				if _, err = s.PurgeSubject(ctx, entry.Request.Namespace, token.Token); err != nil {
					return err
				}
			}
		}
	}
	s.journal = j
	success = true
	return nil
}

// ExpireJournal removes recovery copies only 90 days after first physical
// completion; pending requests never expire merely due to their age.
func (s *Store) ExpireJournal() error {
	if s.journal == nil {
		return nil
	}
	return s.journal.expire(s.now())
}

func (j *journal) close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closed = true
	if j.lock == nil {
		return nil
	}
	err := j.lock.Close()
	j.lock = nil
	return err
}
func (j *journal) finishInitialization() error {
	if err := os.Remove(filepath.Join(j.dir, "initializing")); err != nil {
		return err
	}
	return syncDirectory(j.dir)
}

// CloseJournal releases the OS writer lock during a graceful process shutdown.
func (s *Store) CloseJournal() error {
	if s.journal == nil {
		return nil
	}
	return s.journal.close()
}

// InitializeJournal is an explicit offline operation. It refuses existing
// directories and imports previously accepted ClickHouse revocations first.
func (s *Store) InitializeJournal(ctx context.Context, dir string) error {
	j, err := openJournal(dir, s.tenant.String(), true)
	if err != nil {
		return err
	}
	defer finishResource("close journal", j.close)
	entries := map[string]journalEntry{}
	lastTokenReceipt := map[string]time.Time{}
	if err := s.importJournalTokens(ctx, entries, lastTokenReceipt); err != nil {
		return err
	}
	if err := s.importJournalCompletions(ctx, entries, lastTokenReceipt); err != nil {
		return err
	}
	for id, entry := range entries {
		if entry.CompletedAt != nil && !s.now().Before(entry.CompletedAt.Add(90*24*time.Hour)) {
			delete(entries, id)
			continue
		}
		if entry.Request.EffectiveAt != nil && entry.Request.EffectiveAt.Equal(entry.ReceivedAt) {
			entry.Request.EffectiveAt = nil
		}
		if err := entry.Request.Validate(); err != nil {
			return err
		}
		entry.Request = canonicalRequest(entry.Request)
		entries[id] = entry
	}
	j.entries = entries
	if err := j.save(); err != nil {
		return err
	}
	return j.finishInitialization()
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	defer finishResource("close journal directory", directory.Close)
	return directory.Sync()
}

func (s *Store) importJournalTokens(ctx context.Context, entries map[string]journalEntry, lastTokenReceipt map[string]time.Time) error {
	rows, err := s.conn.Query(ctx, `SELECT revocation_id,namespace,subject_token,subject_token_key_version,
  argMin(effective_at,received_at),min(received_at),argMin(reason_code,received_at)
  FROM dmp_identity_revocation WHERE tenant_id=?
  GROUP BY revocation_id,namespace,subject_token,subject_token_key_version`, s.tenant)
	if err != nil {
		return err
	}
	defer finishResource("close journal tokens", rows.Close)

	for rows.Next() {
		var id uuid.UUID
		var namespace, token, reason string
		var version uint16
		var effective, received time.Time
		if err := rows.Scan(&id, &namespace, &token, &version, &effective, &received, &reason); err != nil {
			return err
		}
		key := id.String()
		if received.After(lastTokenReceipt[key]) {
			lastTokenReceipt[key] = received
		}
		entry, exists := entries[key]
		if !exists {
			entry = journalEntry{Request: Request{RevocationID: key, Namespace: namespace, ReasonCode: reason, EffectiveAt: &effective}, ReceivedAt: received}
		}
		if entry.Request.Namespace != namespace {
			return fmt.Errorf("historical revocation namespace conflict")
		}
		if received.Before(entry.ReceivedAt) {
			entry.ReceivedAt = received
			entry.Request.EffectiveAt = &effective
			entry.Request.ReasonCode = reason
		}
		entry.Request.Tokens = append(entry.Request.Tokens, TokenVersion{Token: token, KeyVersion: version})
		entries[key] = entry
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}
func (s *Store) importJournalCompletions(ctx context.Context, entries map[string]journalEntry, lastTokenReceipt map[string]time.Time) error {
	completed, err := s.conn.Query(ctx, `SELECT revocation_id,min(updated_at) FROM dmp_identity_revocation_status
  WHERE tenant_id=? AND physical_delete_status='completed' GROUP BY revocation_id`, s.tenant)
	if err != nil {
		return err
	}
	defer finishResource("close journal completions", completed.Close)
	for completed.Next() {
		var id uuid.UUID
		var at time.Time
		if err := completed.Scan(&id, &at); err != nil {
			return err
		}
		if entry, ok := entries[id.String()]; ok {
			if lastTokenReceipt[id.String()].After(at) {
				return fmt.Errorf("historical completed ID contains newer tokens; reconcile before initializing journal")
			}
			entry.CompletedAt = &at
			entries[id.String()] = entry
		}
	}
	if err := completed.Err(); err != nil {
		return err
	}
	return nil
}
