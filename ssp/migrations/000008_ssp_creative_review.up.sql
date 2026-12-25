-- Migration: 000008_ssp_creative_review.up.sql
-- Description: Manual creative review state and immutable review history.
-- Existing whitelist rows are legacy-approved so deploying this migration does
-- not stop currently serving creatives; every new or changed creative enters
-- review_state=pending and the bid path ignores anything not approved.
ALTER TABLE dsp_endpoint_creative_whitelist
  ADD COLUMN review_state VARCHAR(16) NOT NULL DEFAULT 'pending' AFTER status;

UPDATE dsp_endpoint_creative_whitelist SET review_state = 'approved';

CREATE TABLE IF NOT EXISTS dsp_endpoint_creative_review (
  review_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  tenant_id BINARY(16) NOT NULL,
  dsp_endpoint_id BINARY(16) NOT NULL,
  creative_id BINARY(16) NOT NULL,
  decision VARCHAR(16) NOT NULL,
  reviewer VARCHAR(128) NOT NULL,
  note VARCHAR(512) NOT NULL,
  reviewed_at DATETIME(6) NOT NULL,
  PRIMARY KEY (review_id),
  KEY idx_creative_review_history (tenant_id, dsp_endpoint_id, creative_id, review_id)
) ENGINE=InnoDB;
