-- Cover per-tenant pending age and terminal counts without reading payloads.
-- Keep the existing (published_at, next_attempt_at) index for ordered claims.
ALTER TABLE ssp_billable_outbox
  ADD INDEX idx_billable_outbox_observe (tenant_id, published_at, status, occurred_at);
