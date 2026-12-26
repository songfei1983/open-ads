package lease

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

// AllocateRuntimeGrants gives one process a bounded, durable slice of both
// budgets. The caller retains requestID across retries of an uncertain commit.
func (s *SQLBudgetStore) AllocateRuntimeGrants(ctx context.Context, lineItemID, owner, requestID string, requested domain.Micros, now time.Time) ([]LeaseGrant, error) {
	return s.allocateRuntimeGrants(ctx, lineItemID, owner, requestID, requested, now, false)
}

// AllocatePacedRuntimeGrants releases one additional 24th of the UTC daily
// limit per hour. The same locked accounts back all replicas and both modes.
func (s *SQLBudgetStore) AllocatePacedRuntimeGrants(ctx context.Context, lineItemID, owner, requestID string, requested domain.Micros, now time.Time) ([]LeaseGrant, error) {
	return s.allocateRuntimeGrants(ctx, lineItemID, owner, requestID, requested, now, true)
}

// Split before multiplying so a large daily limit cannot overflow.
func hourlyLimit(limit int64, now time.Time) int64 {
	hour := int64(now.UTC().Hour() + 1)
	return limit/24*hour + limit%24*hour/24
}

func (s *SQLBudgetStore) allocateRuntimeGrants(ctx context.Context, lineItemID, owner, requestID string, requested domain.Micros, now time.Time, paced bool) ([]LeaseGrant, error) {
	if owner == "" || requestID == "" || requested <= 0 || requested > maxLuaSafeMicros || now.IsZero() {
		return nil, ErrInvalidLease
	}
	now = now.UTC()
	lineItem, err := normalizeUUIDBytes(lineItemID)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer rollbackTx(tx)
	accounts := make([]runtimeAccount, 0, 2)
	for _, scope := range []string{"daily", "lifetime"} {
		digest := sha256.Sum256([]byte("runtime-grant-v1|" + owner + "|" + requestID + "|" + lineItemID + "|" + scope))
		accounts = append(accounts, runtimeAccount{scope: scope, period: normalizePeriodStart(scope, now), leaseID: digest[:16]})
	}

	existing, err := s.existingRuntimeGrants(ctx, tx, accounts, lineItemID)
	if err != nil {
		return nil, err
	}
	if len(existing) != 0 {
		return existing, tx.Commit()
	}
	amount, err := s.lockRuntimeBudget(ctx, tx, accounts, lineItem, requested, now, paced)
	if err != nil {
		return nil, err
	}
	existing, err = s.existingRuntimeGrants(ctx, tx, accounts, lineItemID)
	if err != nil {
		return nil, err
	}
	if len(existing) != 0 {
		return existing, tx.Commit()
	}
	if amount <= 0 {
		return nil, ErrInsufficientBudget
	}
	return s.insertRuntimeGrants(ctx, tx, accounts, lineItem, lineItemID, owner, now, amount)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// RenewRuntimeGrants extends intact owner risk without increasing any balance.
func (s *SQLBudgetStore) RenewRuntimeGrants(ctx context.Context, grants []LeaseGrant, owner string, now time.Time) ([]LeaseGrant, error) {
	now = now.UTC()
	if len(grants) != 2 || owner == "" || !grants[0].PeriodStart.Equal(normalizePeriodStart("daily", now)) {
		return nil, ErrInvalidLease
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer rollbackTx(tx)
	expires := minTime(now.Add(30*time.Second), normalizePeriodStart("daily", now).Add(24*time.Hour))
	result := append([]LeaseGrant(nil), grants...)
	for i, grant := range result {
		id, err := normalizeUUIDBytes(grant.LeaseID)
		if err != nil {
			return nil, err
		}
		update, err := tx.ExecContext(ctx, `UPDATE budget_lease SET expires_at = ?, settlement_grace_until = ?
			WHERE tenant_id = ? AND lease_id = ? AND owner_instance = ? AND runtime_managed = TRUE
			AND status = 'active' AND held_micros > 0 AND settlement_grace_until > ?`,
			expires, expires.Add(15*time.Minute), s.tenantID, id, owner, now)
		if err != nil {
			return nil, err
		}
		count, err := update.RowsAffected()
		if err != nil || count != 1 {
			return nil, ErrInvalidLease
		}
		result[i].ExpiresAt, result[i].RetainUntil = expires, expires.Add(15*time.Minute)
	}
	return result, tx.Commit()
}

// ClaimRuntimeInstall allows only the first installation attempt to create a
// missing Valkey key. Later attempts may inspect it but cannot refill lost data.
func (s *SQLBudgetStore) ClaimRuntimeInstall(ctx context.Context, leaseID string) (bool, error) {
	id, err := normalizeUUIDBytes(leaseID)
	if err != nil {
		return false, err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE budget_lease SET runtime_install_attempted = TRUE
		WHERE tenant_id = ? AND lease_id = ? AND runtime_managed = TRUE
		  AND runtime_install_attempted = FALSE AND status = 'active' AND expires_at > NOW(6)`, s.tenantID, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// createRuntimeDailyAccount rolls the published budget policy into a new UTC
// day. An existing account's policy is exclusively owned by control publishing.
func (s *SQLBudgetStore) createRuntimeDailyAccount(ctx context.Context, tx *sql.Tx, lineItem []byte, period time.Time) error {
	var payload []byte
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM dsp_published_config
        WHERE tenant_id = ? AND aggregate_type = 'line_item' AND aggregate_id = ?`, s.tenantID, lineItem).Scan(&payload); err != nil {
		return fmt.Errorf("read daily budget policy: %w", err)
	}
	var policy domain.LineItem
	if err := json.Unmarshal(payload, &policy); err != nil {
		return err
	}
	if policy.DailyBudgetMicros == 0 {
		// Legacy published projections omit limits. The latest durable daily
		// account carries their last published policy, including any reductions.
		if err := tx.QueryRowContext(ctx, `SELECT budget_limit_micros FROM budget_account
			WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = 'daily'
			ORDER BY period_start DESC LIMIT 1`, s.tenantID, lineItem).Scan(&policy.DailyBudgetMicros); err != nil {
			return err
		}
	}
	if !policy.Active || policy.DailyBudgetMicros <= 0 {
		return ErrInsufficientBudget
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO budget_account
        (tenant_id, line_item_id, budget_scope, period_start, currency, budget_limit_micros, spent_micros, leased_micros, version, updated_at)
        VALUES (?, ?, 'daily', ?, ?, ?, 0, 0, 1, NOW(6))
        ON DUPLICATE KEY UPDATE line_item_id = VALUES(line_item_id)`,
		s.tenantID, lineItem, period, policy.Currency, policy.DailyBudgetMicros)
	return err
}

type runtimeAccount struct {
	scope   string
	period  time.Time
	leaseID []byte
}

func (s *SQLBudgetStore) existingRuntimeGrants(ctx context.Context, tx *sql.Tx, accounts []runtimeAccount, lineItemID string) ([]LeaseGrant, error) {
	rows, err := tx.QueryContext(ctx, `SELECT lease_id, budget_scope, amount_micros,
            expires_at, settlement_grace_until, period_start
            FROM budget_lease WHERE tenant_id = ? AND lease_id IN (?, ?) AND runtime_managed = TRUE
            ORDER BY budget_scope`, s.tenantID, accounts[0].leaseID, accounts[1].leaseID)
	if err != nil {
		return nil, err
	}
	defer func() { reportRowsError(rows.Close()) }()
	var existing []LeaseGrant
	for rows.Next() {
		var grant LeaseGrant
		var id []byte
		var scope string
		if err := rows.Scan(&id, &scope, &grant.Available, &grant.ExpiresAt, &grant.RetainUntil, &grant.PeriodStart); err != nil {
			return nil, err
		}
		grant.LeaseID = hex.EncodeToString(id)
		grant.ScopeID = lineItemID + ":" + scope
		existing = append(existing, grant)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(existing) != 0 && len(existing) != 2 {
		return nil, fmt.Errorf("%w: incomplete runtime grant", ErrInvalidLease)
	}
	return existing, nil
}

func (s *SQLBudgetStore) lockRuntimeBudget(ctx context.Context, tx *sql.Tx, accounts []runtimeAccount, lineItem []byte, requested domain.Micros, now time.Time, paced bool) (int64, error) {
	// Account locks serialize concurrent repeats and competing grant requests.
	amount := int64(requested)
	for _, account := range accounts {
		var limit, spent, leased int64
		err := tx.QueryRowContext(ctx, `SELECT budget_limit_micros, spent_micros, leased_micros
			FROM budget_account WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ? FOR UPDATE`,
			s.tenantID, lineItem, account.scope, account.period).Scan(&limit, &spent, &leased)
		if errors.Is(err, sql.ErrNoRows) && account.scope == "daily" {
			if err := s.createRuntimeDailyAccount(ctx, tx, lineItem, account.period); err != nil {
				return 0, err
			}
			err = tx.QueryRowContext(ctx, `SELECT budget_limit_micros, spent_micros, leased_micros
                FROM budget_account WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ? FOR UPDATE`,
				s.tenantID, lineItem, account.scope, account.period).Scan(&limit, &spent, &leased)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrInsufficientBudget
		}
		if err != nil {
			return 0, err
		}
		if paced && account.scope == "daily" {
			limit = hourlyLimit(limit, now)
		}
		remaining := limit - spent
		if remaining < 0 || leased > remaining {
			amount = 0
		} else {
			amount = min(amount, remaining-leased)
		}
	}
	return amount, nil
}

func (s *SQLBudgetStore) insertRuntimeGrants(ctx context.Context, tx *sql.Tx, accounts []runtimeAccount, lineItem []byte, lineItemID, owner string, now time.Time, amount int64) ([]LeaseGrant, error) {
	// Both scopes stop issuing bids at UTC midnight or 30s, whichever is first.
	expires := minTime(now.Add(30*time.Second), normalizePeriodStart("daily", now).Add(24*time.Hour))
	retain := expires.Add(15 * time.Minute)
	grants := make([]LeaseGrant, 0, 2)
	for _, account := range accounts {
		if _, err := tx.ExecContext(ctx, `UPDATE budget_account SET leased_micros = leased_micros + ?,
			version = version + 1, updated_at = NOW(6)
			WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ?`,
			amount, s.tenantID, lineItem, account.scope, account.period); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO budget_lease
			(tenant_id, lease_id, line_item_id, budget_scope, period_start, owner_instance, amount_micros,
			 held_micros, settlement_grace_until, status, expires_at, runtime_managed)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, TRUE)`,
			s.tenantID, account.leaseID, lineItem, account.scope, account.period, owner, amount, amount, retain, expires); err != nil {
			return nil, err
		}
		grants = append(grants, LeaseGrant{ScopeID: lineItemID + ":" + account.scope,
			LeaseID: hex.EncodeToString(account.leaseID), Available: domain.Micros(amount),
			ExpiresAt: expires, RetainUntil: retain, PeriodStart: account.period})
	}
	return grants, tx.Commit()
}
