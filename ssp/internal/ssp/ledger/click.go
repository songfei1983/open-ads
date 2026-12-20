package ledger

import (
	"context"
	"encoding/hex"
	"errors"
)

// RecordClick never writes billing tables. Concurrent replays return the first
// reference even if a token was reissued for the same impression.
func (s *Store) RecordClick(ctx context.Context, auction, bid, imp, ref string) (string, bool, error) {
	raw, err := hex.DecodeString(ref)
	if err != nil || len(raw) != 16 || auction == "" || bid == "" || imp == "" {
		return "", false, errors.New("invalid click identifiers")
	}
	key := SourceEventKey(s.tenantID, auction, bid, imp, EventTypeImpression, 1)
	_, err = s.db.ExecContext(ctx, `INSERT INTO ssp_click (tenant_id,impression_key,click_ref,clicked_at)
 VALUES (?,?,?,UTC_TIMESTAMP(6))`, s.tenant, key[:], raw)
	if !isDuplicate(err) {
		return ref, false, err
	}
	var first []byte
	err = s.db.QueryRowContext(ctx, `SELECT click_ref FROM ssp_click WHERE tenant_id=? AND impression_key=?`, s.tenant, key[:]).Scan(&first)
	return hex.EncodeToString(first), true, err
}
