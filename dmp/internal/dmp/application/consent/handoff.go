//go:build consentlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Admission is a request-local precheck. It conveys no permission to send.
type Admission struct {
	expected  identity.ConsentScope
	claims    identity.ConsentDecision
	signature []byte
}

var ErrPending = errors.New("handoff outcome pending")

func (a *Synthetic) valid(u Admission, expiry time.Time) bool {
	keys := map[string]ed25519.PublicKey{a.authority.keyID: a.authority.key.Public().(ed25519.PublicKey)}
	return u.expected.Tenant == a.authority.tenant && validSubject(u.expected.SubjectRef) &&
		u.claims.VerifySignature(keys, u.signature, u.expected, a.authority.now(), expiry)
}

func (a *Synthetic) Admit(ctx context.Context, s identity.ConsentScope, d identity.ConsentDecision, sig []byte) (Admission, error) {
	u := Admission{s, d, append([]byte(nil), sig...)}
	if !a.valid(u, d.ExpiresAt) {
		return Admission{}, ErrDenied
	}
	err := a.active(ctx, s, func(expiry time.Time) error {
		if !a.valid(u, expiry) {
			return ErrDenied
		}
		return nil
	})
	if err != nil {
		return Admission{}, ErrDenied
	}
	return u, nil
}

// The ticket is stable across signature refreshes for the same immutable
// provisioned scope. Retrying cannot extend a lease or reopen a terminal row.
func ticket(s identity.ConsentScope) []byte {
	data, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	h := sha256.Sum256(append([]byte("handoff/v1\x00"), data...))
	return h[:]
}

func (a *Synthetic) Finalize(ctx context.Context, u Admission) error {
	return a.transition(ctx, u, false)
}

// Serialize with BeginDeny on the same primary and subject row. No network
// delivery happens under this lock. A failed commit never authorizes sending.
func (a *Synthetic) transition(ctx context.Context, u Admission, start bool) (result error) {
	// Export requires a separate resource authority, disclosure policy and watermark.
	if u.expected.Purpose == "export" {
		return ErrDenied
	}
	if !a.valid(u, u.claims.ExpiresAt) {
		return ErrDenied
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrDenied
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = ErrPending
		}
	}()
	s := u.expected
	deadline, err := a.lockGrant(ctx, tx, u)
	if err != nil {
		return ErrDenied
	}
	id := ticket(s)
	if start {
		res, e := tx.ExecContext(ctx, `UPDATE synthetic_handoff SET state='sending'
 WHERE tenant=? AND subject_ref=? AND ticket=? AND state='ready' AND deadline>UTC_TIMESTAMP(6)`, s.Tenant, s.SubjectRef, id)
		if e != nil {
			return ErrDenied
		}
		n, e := res.RowsAffected()
		if e != nil || n != 1 {
			return ErrDenied
		}
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_handoff(tenant,subject_ref,ticket,deadline,state)
 VALUES(?,?,?,LEAST(?,UTC_TIMESTAMP(6)+INTERVAL 2 SECOND),'ready')
 ON DUPLICATE KEY UPDATE ticket=ticket`, s.Tenant, s.SubjectRef, id, deadline)
		if err != nil {
			return ErrDenied
		}
	}
	if !a.valid(u, deadline) {
		return ErrDenied
	}
	if tx.Commit() != nil {
		return ErrPending
	}
	return nil
}

func (a *Synthetic) lockGrant(ctx context.Context, tx *sql.Tx, u Admission) (time.Time, error) {
	s := u.expected
	end, err := grantEnd(ctx, tx, s, true)
	if err != nil || !a.valid(u, end) {
		return time.Time{}, ErrDenied
	}
	lease := rand.Text()
	if err := a.gate.Admit(ctx, namespace, s.SubjectRef, lease); err != nil {
		return time.Time{}, err
	}
	if err := a.gate.Finalize(ctx, namespace, s.SubjectRef, lease); err != nil {
		return time.Time{}, err
	}
	return u.claims.ExpiresAt.UTC(), nil
}

// Cancel is proof of non-dispatch only when the durable send claim never won.
func (a *Synthetic) Cancel(ctx context.Context, s identity.ConsentScope) error {
	return a.finish(ctx, s, "ready", "cancelled")
}

func (a *Synthetic) finish(ctx context.Context, s identity.ConsentScope, from, to string) error {
	if s.Tenant != a.authority.tenant || !validSubject(s.SubjectRef) {
		return ErrDenied
	}
	id := ticket(s)
	_, err := a.db.ExecContext(ctx, `UPDATE synthetic_handoff SET state=? WHERE tenant=? AND subject_ref=? AND ticket=? AND state=?`, to, s.Tenant, s.SubjectRef, id, from)
	if err != nil {
		return ErrPending
	}
	var state string
	err = a.db.QueryRowContext(ctx, "SELECT state FROM synthetic_handoff WHERE tenant=? AND subject_ref=? AND ticket=?", s.Tenant, s.SubjectRef, id).Scan(&state)
	if err != nil || (state != to && (state != "matched" || to != "delivered")) {
		return ErrPending
	}
	return nil
}

// Drained concerns this prototype's irreversible tombstone and durable
// handoffs. A close receipt never resolves an unknown send.
// Neither elapsed time nor an empty Valkey lease set suffices.
func (a *Synthetic) Drained(ctx context.Context, subject string) (bool, error) {
	if !validSubject(subject) {
		return false, ErrDenied
	}
	var done bool
	err := a.db.QueryRowContext(ctx, `SELECT denied=1 AND NOT EXISTS(
 SELECT 1 FROM synthetic_frequency_drain d
 JOIN synthetic_frequency_grant g USING(tenant,subject_ref,scope_ticket)
 LEFT JOIN synthetic_frequency_ack a ON a.tenant=d.tenant AND a.subject_ref=d.subject_ref
 AND a.deny_epoch=d.deny_epoch AND a.scope_ticket=d.scope_ticket AND a.body_digest=g.body_digest
 LEFT JOIN synthetic_handoff h ON h.tenant=d.tenant AND h.subject_ref=d.subject_ref AND h.ticket=d.scope_ticket
 WHERE d.tenant=c.tenant AND d.subject_ref=c.subject_ref AND
 (d.deny_epoch<>c.deny_epoch OR g.deny_epoch+1<>d.deny_epoch OR a.scope_ticket IS NULL
 OR (d.handoff_state IS NULL AND h.ticket IS NOT NULL)
 OR (d.handoff_state IS NOT NULL AND (h.ticket IS NULL OR NOT (
 (d.handoff_state IN ('ready','cancelled') AND h.state='cancelled') OR
 (d.handoff_state IN ('sending','delivered') AND h.state='delivered'))))))
 AND NOT EXISTS(
 SELECT 1 FROM synthetic_handoff h WHERE h.tenant=c.tenant AND h.subject_ref=c.subject_ref AND h.state IN ('ready','sending'))
 FROM synthetic_consent c WHERE tenant=? AND subject_ref=?`, a.authority.tenant, subject).Scan(&done)
	if err != nil || !done {
		return false, err
	}
	if err := a.gate.Ready(ctx); err != nil {
		return false, ErrPending
	}
	_, err = a.gate.Deny(ctx, namespace, subject, "withdrawal")
	return err == nil, err
}
