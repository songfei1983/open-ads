//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
)

// Re-check the permanent fence on both claim and acknowledgement. Once denied,
// no new handoff can be registered for this subject.
// Generic receiver must never consume the paired table assignment.
const eligibleErase = drainedTask + " AND w.paired_ticket IS NULL"

const drainedTask = ` WHERE w.tenant=? AND w.subject_ref=? AND w.scope_digest=? AND w.deny_epoch=? AND w.action=?
 AND EXISTS (SELECT 1 FROM synthetic_consent c WHERE c.tenant=w.tenant AND c.subject_ref=w.subject_ref
 AND c.deny_epoch=w.deny_epoch AND c.denied=1 AND c.deny_requested=1)
 AND NOT EXISTS (SELECT 1 FROM synthetic_handoff h WHERE h.tenant=w.tenant AND h.subject_ref=w.subject_ref
 AND h.state IN ('ready','sending'))`

type exchangeErase func(ctx context.Context, target, claim string, first bool) ([]byte, error)

func eraseID(k TaskKey) string {
	raw := fmt.Appendf(nil, "%s/%s/%s/%d/%s", k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action)
	hash := sha256.Sum256(append([]byte("erase_metrics/v1\x00"), raw...))
	return hex.EncodeToString(hash[:])
}

func deletionProof(id, claim string) []byte { return []byte("deleted/v1/" + id + "/" + claim) }

// A lost commit reply or a crash after claim never authorizes a second POST.
// An absent receipt requires investigation, even if the destination looks empty.
func (a *Synthetic) executeErase(ctx context.Context, k TaskKey, pub ed25519.PublicKey, exchange exchangeErase) error {
	if _, err := NewCheckpoint(k); err != nil || k.Tenant != a.authority.tenant || (k.Action != EraseMetrics && k.Action != UnlinkOrder) || len(pub) != ed25519.PublicKeySize || exchange == nil {
		return ErrDenied
	}
	if drained, err := a.Drained(ctx, k.SubjectRef); err != nil || !drained {
		return ErrPending
	}
	return a.claimErase(ctx, k, pub, exchange, "")
}

func (a *Synthetic) claimErase(ctx context.Context, k TaskKey, pub ed25519.PublicKey, exchange exchangeErase, hash string) error {
	args := []any{k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action}
	where, target := eligibleErase, eraseID(k)
	if hash != "" {
		where = drainedTask + pairedCondition
		args = append(args, hash)
		target = pairedEraseID(k, hash)
	}
	candidate := rand.Text()
	result, err := a.db.ExecContext(ctx, "UPDATE synthetic_withdrawal_task w SET claim_id=?"+where+" AND state='pending' AND claim_id IS NULL", append([]any{candidate}, args...)...)
	if err != nil {
		return ErrPending
	}
	n, err := result.RowsAffected()
	if err != nil {
		return ErrPending
	}
	var claim, state string
	var proof []byte
	err = a.db.QueryRowContext(ctx, "SELECT claim_id,state,receipt FROM synthetic_withdrawal_task w"+where, args...).Scan(&claim, &state, &proof)
	if err != nil || claim == "" {
		return ErrDenied
	}
	message := deletionProof(target, claim)
	if state == "confirmed" {
		if !ed25519.Verify(pub, message, proof) {
			return ErrDenied
		}
		return nil
	}
	proof, err = exchange(ctx, target, claim, n == 1 && claim == candidate)
	if err != nil || !ed25519.Verify(pub, message, proof) {
		return ErrPending
	}
	return a.confirmErase(ctx, where, args, claim, proof)
}

func (a *Synthetic) confirmErase(ctx context.Context, where string, args []any, claim string, proof []byte) error {
	params := append([]any{proof}, args...)
	result, err := a.db.ExecContext(ctx, "UPDATE synthetic_withdrawal_task w SET receipt=?,state='confirmed'"+where+" AND state='pending' AND claim_id=?", append(params, claim)...)
	if err != nil {
		return ErrPending
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrPending
	}
	return nil
}

func (o *Outbound) eraseExchange(ctx context.Context, target, claim string, first bool) ([]byte, error) {
	method := http.MethodGet
	if first {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, o.base+"erase/"+target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Claim", claim)
	res, err := o.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.Body.Close() != nil || res.StatusCode != http.StatusNoContent {
		return nil, ErrPending
	}
	return hex.DecodeString(res.Header.Get("X-Deletion-Proof"))
}

// Recheck the same receipt binding at claim, lookup and confirmation.
const pairedCondition = ` AND w.paired_hash=? AND w.paired_state IN ('sending','delivered')
 AND EXISTS (SELECT 1 FROM synthetic_handoff h WHERE h.tenant=w.tenant AND h.subject_ref=w.subject_ref AND h.ticket=w.paired_ticket AND h.state='delivered')`

func pairedEraseID(k TaskKey, hash string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("paired-erase/v1/"+eraseID(k)+"/"+hash)))
}

// The resource is resolved by the authority, never from a deletion request.
func (a *Synthetic) executePairedErase(ctx context.Context, k TaskKey, pub ed25519.PublicKey, exchange exchangeErase) error {
	hash, err := a.pairedTarget(ctx, k)
	if err != nil {
		return err
	}
	if len(pub) != ed25519.PublicKeySize || exchange == nil {
		return ErrDenied
	}
	if drained, err := a.Drained(ctx, k.SubjectRef); err != nil || !drained {
		return ErrPending
	}
	return a.claimErase(ctx, k, pub, exchange, hash)
}
