package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ReviewCreative records one manual review decision and republishes the
// endpoint snapshot in the same transaction. A changed creative has already
// been reset to pending by UpsertCreativeRegistry, so approving it is a
// separate, auditable operator action.
func (s *SQLStore) ReviewCreative(ctx context.Context, endpointID, creativeID string, input CreativeReviewDecision) (CreativeReviewResult, error) {
	endpointBytes, err := decodeID(endpointID)
	if err != nil {
		return CreativeReviewResult{}, err
	}
	creativeBytes, err := decodeID(creativeID)
	if err != nil {
		return CreativeReviewResult{}, err
	}
	if err := ValidateCreativeReviewDecision(&input); err != nil {
		return CreativeReviewResult{}, err
	}

	// Lock order: endpoint row, then whitelist row, matching the creative
	// registry upsert. The endpoint row lock serializes concurrent reviews.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return CreativeReviewResult{}, fmt.Errorf("begin creative review: %w", err)
	}
	defer tx.Rollback()

	var currentVersion, publishedVersion uint64
	if err := tx.QueryRowContext(ctx, `SELECT version, published_version FROM dsp_endpoint
		WHERE tenant_id = ? AND dsp_endpoint_id = ? FOR UPDATE`, s.tenantID, endpointBytes).
		Scan(&currentVersion, &publishedVersion); errors.Is(err, sql.ErrNoRows) {
		return CreativeReviewResult{}, ErrNotFound
	} else if err != nil {
		return CreativeReviewResult{}, fmt.Errorf("lock dsp endpoint for review: %w", err)
	}
	if publishedVersion == 0 {
		return CreativeReviewResult{}, ErrRegistryNotReady
	}

	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM dsp_endpoint_creative_whitelist
		WHERE tenant_id = ? AND dsp_endpoint_id = ? AND creative_id = ? FOR UPDATE`,
		s.tenantID, endpointBytes, creativeBytes).Scan(&existing); errors.Is(err, sql.ErrNoRows) {
		return CreativeReviewResult{}, ErrNotFound
	} else if err != nil {
		return CreativeReviewResult{}, fmt.Errorf("lock creative for review: %w", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := tx.ExecContext(ctx, `UPDATE dsp_endpoint_creative_whitelist SET review_state = ?
		WHERE tenant_id = ? AND dsp_endpoint_id = ? AND creative_id = ?`,
		input.Decision, s.tenantID, endpointBytes, creativeBytes); err != nil {
		return CreativeReviewResult{}, mapWriteError(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dsp_endpoint_creative_review
		(tenant_id, dsp_endpoint_id, creative_id, decision, reviewer, note, reviewed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.tenantID, endpointBytes, creativeBytes, input.Decision, input.Reviewer, input.Note, now); err != nil {
		return CreativeReviewResult{}, mapWriteError(err)
	}

	newVersion := currentVersion + 1
	if _, err := tx.ExecContext(ctx, `UPDATE dsp_endpoint SET version = ?, published_version = ?,
		updated_at = UTC_TIMESTAMP(6) WHERE tenant_id = ? AND dsp_endpoint_id = ?`,
		newVersion, newVersion, s.tenantID, endpointBytes); err != nil {
		return CreativeReviewResult{}, mapWriteError(err)
	}
	payload, err := s.buildPublishedPayload(ctx, tx, AggregateDSPEndpoint, endpointBytes, newVersion)
	if err != nil {
		return CreativeReviewResult{}, err
	}
	if err := s.writePublishedConfig(ctx, tx, AggregateDSPEndpoint, endpointBytes, newVersion, payload); err != nil {
		return CreativeReviewResult{}, err
	}
	if err := s.writeOutbox(ctx, tx, AggregateDSPEndpoint, endpointBytes, newVersion); err != nil {
		return CreativeReviewResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return CreativeReviewResult{}, fmt.Errorf("commit creative review: %w", err)
	}
	return CreativeReviewResult{
		DSPEndpointID: endpointID,
		CreativeID:    creativeID,
		ReviewState:   input.Decision,
		Version:       newVersion,
	}, nil
}

// ListCreativeReviews returns newest-first immutable review events. An empty
// creativeID lists all reviews for the endpoint.
func (s *SQLStore) ListCreativeReviews(ctx context.Context, endpointID, creativeID string) (CreativeReviewHistoryResponse, error) {
	endpointBytes, err := decodeID(endpointID)
	if err != nil {
		return CreativeReviewHistoryResponse{}, err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM dsp_endpoint WHERE tenant_id = ? AND dsp_endpoint_id = ?`,
		s.tenantID, endpointBytes).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return CreativeReviewHistoryResponse{}, ErrNotFound
	} else if err != nil {
		return CreativeReviewHistoryResponse{}, err
	}

	query := `SELECT review_id, creative_id, decision, reviewer, note, reviewed_at
		FROM dsp_endpoint_creative_review WHERE tenant_id = ? AND dsp_endpoint_id = ?`
	args := []any{s.tenantID, endpointBytes}
	if creativeID != "" {
		creativeBytes, err := decodeID(creativeID)
		if err != nil {
			return CreativeReviewHistoryResponse{}, err
		}
		query += ` AND creative_id = ?`
		args = append(args, creativeBytes)
	}
	query += ` ORDER BY review_id DESC LIMIT 500`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return CreativeReviewHistoryResponse{}, fmt.Errorf("list creative reviews: %w", err)
	}
	defer rows.Close()
	response := CreativeReviewHistoryResponse{DSPEndpointID: endpointID, Reviews: []CreativeReviewEvent{}}
	for rows.Next() {
		var event CreativeReviewEvent
		var id []byte
		var reviewedAt time.Time
		if err := rows.Scan(&event.ReviewID, &id, &event.Decision, &event.Reviewer, &event.Note, &reviewedAt); err != nil {
			return CreativeReviewHistoryResponse{}, fmt.Errorf("scan creative review: %w", err)
		}
		event.CreativeID = fmt.Sprintf("%x", id)
		event.ReviewedAt = reviewedAt.UTC().Format(time.RFC3339Nano)
		response.Reviews = append(response.Reviews, event)
	}
	return response, rows.Err()
}
