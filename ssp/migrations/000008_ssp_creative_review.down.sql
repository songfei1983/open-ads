-- Migration: 000008_ssp_creative_review.down.sql
-- Rollback manual creative review state and review history.
DROP TABLE IF EXISTS dsp_endpoint_creative_review;
ALTER TABLE dsp_endpoint_creative_whitelist
  DROP COLUMN review_state;
