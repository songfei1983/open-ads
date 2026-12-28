package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

// VASTCreative is a managed inline video creative.
type VASTCreative = domain.VideoCreative

func (s *SQLStore) createVAST(ctx context.Context, c VASTCreative) (VASTCreative, error) {
	id, err := domain.NewUUIDv7()
	if err != nil {
		return c, err
	}
	c.ID = id
	if _, err = c.Document(); err != nil {
		return c, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO dsp_vast_creative
 (tenant_id,creative_id,title,media_url,impression_url,click_url,width_px,height_px,duration_seconds,line_item_id)
 VALUES (?,?,?,?,?,?,?,?,?,NULLIF(?,''))`, s.tenantID, c.ID, c.Title, c.MediaURL, c.ImpressionURL, c.ClickURL, c.Width, c.Height, c.Duration, c.LineItemID)
	if err == nil {
		c.Version = 1
		c.PublishedVersion = 0
		c.PublishStatus = "draft"
	}
	return c, err
}

func (s *SQLStore) listVAST(ctx context.Context) ([]VASTCreative, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT creative_id,title,media_url,impression_url,click_url,width_px,height_px,duration_seconds,COALESCE(line_item_id,''),version,published_version
 FROM dsp_vast_creative WHERE tenant_id=? ORDER BY creative_id`, s.tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { reportRowsError(rows.Close()) }()
	result := []VASTCreative{}
	for rows.Next() {
		var c VASTCreative
		if err := rows.Scan(&c.ID, &c.Title, &c.MediaURL, &c.ImpressionURL, &c.ClickURL, &c.Width, &c.Height, &c.Duration, &c.LineItemID, &c.Version, &c.PublishedVersion); err != nil {
			return nil, err
		}
		c.PublishStatus = "draft"
		if c.PublishedVersion == c.Version && c.PublishedVersion > 0 {
			c.PublishStatus = "published"
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func (h *handler) vastStore(w http.ResponseWriter) *SQLStore {
	s := h.store
	if s == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "VAST store unavailable")
	}
	return s
}
func (h *handler) listVASTCreatives(w http.ResponseWriter, r *http.Request) {
	s := h.vastStore(w)
	if s == nil {
		return
	}
	rows, err := s.listVAST(r.Context())
	if err != nil {
		writeAPIError(w, 500, "internal_error", "cannot list VAST creatives")
		return
	}
	writeJSON(w, 200, rows)
}
func (h *handler) createVASTCreative(w http.ResponseWriter, r *http.Request) {
	s := h.vastStore(w)
	if s == nil {
		return
	}
	var c VASTCreative
	if !decodeBody(w, r, &c) {
		return
	}
	c.ID = "00000000000000000000000000000000"
	if c.LineItemID != "" {
		if domain.ValidateUUID32(c.LineItemID) != nil {
			writeAPIError(w, 400, "invalid_request", "invalid line item ID")
			return
		}
		if _, err := c.Metadata(hex.EncodeToString(s.tenantID)); err != nil {
			writeAPIError(w, 400, "invalid_request", "linked video requires a valid click URL")
			return
		}
	}
	if len(c.Title) > 128 || c.Width > 10000 || c.Height > 10000 {
		writeAPIError(w, 400, "invalid_request", "invalid creative dimensions or title")
		return
	}
	if _, err := c.Document(); err != nil {
		writeAPIError(w, 400, "invalid_request", "invalid VAST creative")
		return
	}
	saved, err := s.createVAST(r.Context(), c)
	if err != nil {
		writeAPIError(w, 500, "internal_error", "cannot save VAST creative")
		return
	}
	writeJSON(w, 201, saved)
}

// updateVASTCreative changes the catalog entry. Sync the DSP registry after editing.
func (h *handler) updateVASTCreative(w http.ResponseWriter, r *http.Request) {
	s := h.vastStore(w)
	if s == nil {
		return
	}
	id := r.PathValue("id")
	if domain.ValidateUUID32(id) != nil {
		writeAPIError(w, 400, "invalid_request", "invalid creative ID")
		return
	}
	var c VASTCreative
	if !decodeBody(w, r, &c) {
		return
	}
	c.ID = id
	if len(c.Title) > 128 || c.Width > 4096 || c.Height > 4096 ||
		(c.LineItemID != "" && domain.ValidateUUID32(c.LineItemID) != nil) {
		writeAPIError(w, 400, "invalid_request", "invalid video creative")
		return
	}
	if _, err := c.Metadata(hex.EncodeToString(s.tenantID)); err != nil {
		writeAPIError(w, 400, "invalid_request", "invalid video creative")
		return
	}
	result, err := s.db.ExecContext(r.Context(), `UPDATE dsp_vast_creative SET title=?,media_url=?,
 impression_url=?,click_url=?,width_px=?,height_px=?,duration_seconds=?,line_item_id=NULLIF(?,'')
 ,version=version+1 WHERE tenant_id=? AND creative_id=? AND version=?`, c.Title, c.MediaURL, c.ImpressionURL, c.ClickURL,
		c.Width, c.Height, c.Duration, c.LineItemID, s.tenantID, id, c.Version)
	if err != nil {
		writeAPIError(w, 500, "internal_error", "cannot update video")
		return
	}
	n, err := result.RowsAffected()
	if err != nil {
		writeAPIError(w, 500, "internal_error", "cannot update video")
		return
	}
	if n == 0 {
		writeAPIError(w, 409, "version_conflict", "video version changed or creative not found")
		return
	}
	c.Version++
	c.PublishStatus = "draft"
	if err = s.db.QueryRowContext(r.Context(), `SELECT published_version FROM dsp_vast_creative WHERE tenant_id=? AND creative_id=?`, s.tenantID, id).Scan(&c.PublishedVersion); err != nil {
		writeAPIError(w, 500, "internal_error", "cannot read video version")
		return
	}
	writeJSON(w, 200, c)
}

// publishVASTCreative freezes the requested draft for bidding and registry sync.
func (h *handler) publishVASTCreative(w http.ResponseWriter, r *http.Request) {
	s := h.vastStore(w)
	if s == nil {
		return
	}
	id := r.PathValue("id")
	var input struct {
		Version uint64 `json:"version"`
	}
	if domain.ValidateUUID32(id) != nil {
		writeAPIError(w, 400, "invalid_request", "invalid creative ID")
		return
	}
	if !decodeBody(w, r, &input) {
		return
	}
	if input.Version == 0 {
		writeAPIError(w, 400, "invalid_request", "version required")
		return
	}
	result, err := s.db.ExecContext(r.Context(), `UPDATE dsp_vast_creative SET published_version=version,
 published_payload=JSON_OBJECT('id',creative_id,'title',title,'media_url',media_url,
 'impression_url',impression_url,'click_url',click_url,'width',width_px,'height',height_px,
 'duration_seconds',duration_seconds,'line_item_id',COALESCE(line_item_id,''))
 WHERE tenant_id=? AND creative_id=? AND version=? AND published_version<version`,
		s.tenantID, id, input.Version)
	if err != nil {
		writeAPIError(w, 500, "internal_error", "cannot publish video")
		return
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		writeAPIError(w, 409, "version_conflict", "video version already published or changed")
		return
	}
	writeJSON(w, 202, map[string]any{"id": id, "version": input.Version, "publish_status": "published"})
}

func (h *handler) getVASTDocument(w http.ResponseWriter, r *http.Request) {
	s := h.vastStore(w)
	if s == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 {
		writeAPIError(w, 400, "invalid_request", "invalid creative ID")
		return
	}
	rows, err := s.listVAST(r.Context())
	if err != nil {
		writeAPIError(w, 500, "internal_error", "cannot read VAST creative")
		return
	}
	for _, c := range rows {
		if c.ID != id {
			continue
		}
		b, err := c.Document()
		if err != nil && !errors.Is(err, context.Canceled) {
			writeAPIError(w, 500, "internal_error", "cannot render VAST")
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, err = w.Write(b)
		reportWriteError(err)
		return
	}
	writeAPIError(w, 404, "not_found", "VAST creative not found")
}

// VideoCreatives supplies linked video creatives to the bidder and registry sync.
func (s *SQLStore) VideoCreatives(ctx context.Context) ([]domain.VideoCreative, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT published_payload FROM dsp_vast_creative
 WHERE tenant_id=? AND published_version>0 AND published_payload IS NOT NULL ORDER BY creative_id`, s.tenantID)
	if err != nil {
		return nil, err
	}
	defer func() { reportRowsError(rows.Close()) }()
	result := []domain.VideoCreative{}
	for rows.Next() {
		var payload []byte
		var c domain.VideoCreative
		if err = rows.Scan(&payload); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(payload, &c); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}
