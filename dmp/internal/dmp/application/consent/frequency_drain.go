//go:build consentlive

package consent

import (
	"context"
	"database/sql"
)

// Called under the subject's exclusive lock, in the tombstone transaction.
// Freeze all tickets, including those without a handoff. Single-grant close
// remains the responsibility of the existing authenticated receiver path.
func freezeFrequency(ctx context.Context, tx *sql.Tx, tenant, subject string, epoch uint64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO synthetic_frequency_drain
 (tenant,subject_ref,deny_epoch,opportunity,scope_ticket,handoff_state)
 SELECT g.tenant,g.subject_ref,?,g.opportunity,g.scope_ticket,h.state
 FROM synthetic_frequency_grant g LEFT JOIN synthetic_handoff h
 ON h.tenant=g.tenant AND h.subject_ref=g.subject_ref AND h.ticket=g.scope_ticket
 WHERE g.tenant=? AND g.subject_ref=? AND EXISTS(
 SELECT 1 FROM synthetic_frequency_grant x WHERE x.tenant=g.tenant
 AND x.subject_ref=g.subject_ref AND x.opportunity<>g.opportunity)`, epoch+1, tenant, subject)
	return err
}
