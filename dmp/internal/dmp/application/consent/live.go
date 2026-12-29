//go:build consentlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"regexp"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/gate"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/valkey"
	"github.com/songfei1983/open-ads/identity"
)

const namespace = "consent-v1"

var tenantName = regexp.MustCompile("^[a-z0-9-]{1,64}$")

// Synthetic owns a private SQL primary and isolated Valkey keyspace. Never
// recover a production audience gate from this deliberately narrow fixture.
type Synthetic struct {
	authority Authority
	db        *sql.DB
	gate      *gate.Gate
}

func NewSynthetic(db *sql.DB, cache *valkey.Client, tenant, keyID string, seed []byte) (*Synthetic, error) {
	if db == nil || cache == nil || !tenantName.MatchString(tenant) || keyID == "" || len(seed) != ed25519.SeedSize {
		return nil, ErrDenied
	}
	a := &Synthetic{db: db, gate: gate.New(cache, tenant)}
	a.authority = Authority{tenant: tenant, keyID: keyID, key: ed25519.NewKeyFromSeed(seed), now: time.Now, active: a.active}
	return a, nil
}

func (a *Synthetic) Issue(ctx context.Context, s identity.ConsentScope) (identity.ConsentDecision, []byte, error) {
	return a.authority.Issue(ctx, s)
}

// Provision inserts one trusted synthetic grant. No overwrite, renewal or
// reactivation is permitted, even after withdrawal.
func (a *Synthetic) Provision(ctx context.Context, s identity.ConsentScope, end time.Time) error {
	if s.Purpose != "audience_lookup" {
		return ErrDenied
	}
	return a.provision(ctx, s, end)
}

func (a *Synthetic) provision(ctx context.Context, s identity.ConsentScope, end time.Time) error {
	now := a.authority.now().UTC()
	probe := identity.ConsentDecision{SchemaVersion: 1, ConsentScope: s, Issuer: "dmp", Decision: "allow", IssuedAt: now, ExpiresAt: now.Add(time.Second)}
	if s.Tenant != a.authority.tenant || s.KeyID != a.authority.keyID || !end.After(now) || !validSubject(s.SubjectRef) || probe.SigningInput() == nil {
		return ErrDenied
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `INSERT INTO synthetic_consent (tenant,subject_ref,deny_epoch,scope_bytes,expires_at) VALUES(?,?,?,?,?)`, s.Tenant, s.SubjectRef, s.DenyEpoch, data, end.UTC())
	return err
}

func validSubject(s string) bool {
	return identity.Normalize(s) == s && identity.Default().Validate(s) == nil
}

// Hold the SQL grant lock through signature generation and the online lookup
// check. Finalize here releases only an internal query, never a disclosure.
func (a *Synthetic) active(ctx context.Context, s identity.ConsentScope, use func(time.Time) error) (result error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if tx.Rollback() != nil {
			result = ErrDenied
		}
	}()
	end, err := grantEnd(ctx, tx, s, false)
	if err != nil {
		return err
	}
	lease := rand.Text()
	if err := a.gate.Admit(ctx, namespace, s.SubjectRef, lease); err != nil {
		return err
	}
	err = use(end)
	if done := a.gate.Finalize(ctx, namespace, s.SubjectRef, lease); done != nil {
		return done
	}
	return err
}

// BeginDeny installs an irreversible SQL tombstone before propagating denial.
// Retrying repairs an unknown acknowledgement without advancing twice. Success
// says only that both barriers were written, never that handoffs are drained.
func (a *Synthetic) BeginDeny(ctx context.Context, subject string) error {
	if !validSubject(subject) {
		return ErrDenied
	}
	// A durable request blocks use even if the following enqueue rolls back.
	_, err := a.db.ExecContext(ctx, `INSERT INTO synthetic_consent(tenant,subject_ref,deny_epoch,denied,deny_requested)
 VALUES(?,?,1,1,1) ON DUPLICATE KEY UPDATE deny_requested=1`, a.authority.tenant, subject)
	if err != nil {
		return err
	}
	if err = a.commitWithdrawal(ctx, subject); err != nil {
		return err
	}
	_, err = a.gate.Deny(ctx, namespace, subject, "withdrawal")
	return err
}

// Repair missing deny keys even when a peer has already restored the epoch.
// Do not make a missing epoch ready before all persisted denials are present.
func (a *Synthetic) Recover(ctx context.Context) (result error) {
	rows, err := a.db.QueryContext(ctx, "SELECT subject_ref FROM synthetic_consent WHERE tenant=? AND (denied=1 OR deny_requested=1)", a.authority.tenant)
	if err != nil {
		return err
	}
	defer func() {
		if rows.Close() != nil {
			result = ErrDenied
		}
	}()
	var entries []gate.DenyEntry
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return err
		}
		if !validSubject(ref) {
			return ErrDenied
		}
		if _, err := a.gate.Deny(ctx, namespace, ref, "withdrawal"); err != nil {
			return err
		}
		entries = append(entries, gate.DenyEntry{Namespace: namespace, Token: ref, ReasonCode: "withdrawal"})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = a.gate.EnsureEpoch(ctx, entries)
	return err
}
