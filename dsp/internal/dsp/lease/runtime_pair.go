package lease

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

var errIndividualChecks = errors.New("settlement requires individual checks")

type runtimePair struct {
	item, daily, lifetime []byte
}

func pairFor(p SettlementParams) *runtimePair {
	if len(p.Demands) != 2 {
		return nil
	}
	d, l := p.Demands[0], p.Demands[1]
	line, scope, ok := strings.Cut(d.ScopeID, ":")
	if !ok || scope != "daily" || l.ScopeID != line+":lifetime" || d.AmountMicros <= 0 ||
		d.AmountMicros != l.AmountMicros || p.ActualAmount < 0 || p.ActualAmount > d.AmountMicros {
		return nil
	}
	ids := []string{line, p.LeaseIDs[d.ScopeID], p.LeaseIDs[l.ScopeID]}
	var decoded [3][]byte
	for i, id := range ids {
		if len(id) != 32 || domain.ValidateUUID32(id) != nil {
			return nil
		}
		b, err := hex.DecodeString(id)
		if err != nil {
			return nil
		}
		decoded[i] = b
	}
	return &runtimePair{decoded[0], decoded[1], decoded[2]}
}

// Apply both scopes under the caller's transaction. Only known guard failures,
// duplicate keys and pre-migration databases can retry via the full audit path.
func (s *SQLBudgetStore) applyPair(ctx context.Context, tx *sql.Tx, p SettlementParams, pair *runtimePair, res, source []byte, currency string, now time.Time) error {
	var grace time.Time
	err := tx.QueryRowContext(ctx, `CALL settle_runtime_pair_v1(?,?,?,?,?,?,?,?,?,?,?)`,
		s.tenantID, pair.item, pair.daily, pair.lifetime, res, source, string(p.Outcome),
		p.Demands[0].AmountMicros, p.ActualAmount, currency, now).Scan(&grace)
	if err != nil {
		var dbErr *mysql.MySQLError
		if errors.As(err, &dbErr) {
			switch dbErr.Number {
			case 1305:
				s.pairUnavailable.Store(true)
				return errIndividualChecks
			case 30001, 1062:
				return errIndividualChecks
			}
		}
		return fmt.Errorf("apply runtime pair: %w", err)
	}
	// Check after both locks, not only at statement start.
	if !time.Now().UTC().Before(grace) {
		return errIndividualChecks
	}
	return nil
}
