-- Migration: 000009_ssp_notice_outbox.up.sql
-- Description: Durable, retryable delivery of ADX win/loss notices.
CREATE TABLE IF NOT EXISTS ssp_notice_outbox (
  tenant_id BINARY(16) NOT NULL,
  notice_id VARCHAR(64) NOT NULL,
  endpoint_id VARCHAR(64) NOT NULL,
  auction_id VARCHAR(255) NOT NULL,
  bid_id VARCHAR(255) NOT NULL,
  url_template VARCHAR(2048) NOT NULL,
  reason SMALLINT UNSIGNED NOT NULL,
  price_micros BIGINT NOT NULL,
  replay_safe TINYINT(1) NOT NULL DEFAULT 0,
  signing_secret VARBINARY(256) NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'pending',
  attempt_count INT UNSIGNED NOT NULL DEFAULT 0,
  next_attempt_at DATETIME(6) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  last_http_status SMALLINT UNSIGNED NULL,
  last_error_class VARCHAR(64) NULL,
  PRIMARY KEY (tenant_id, notice_id),
  KEY idx_notice_outbox_due (tenant_id, status, next_attempt_at),
  KEY idx_notice_outbox_created (tenant_id, created_at)
) ENGINE=InnoDB;
