-- Migration: 000007_ssp_dsp_signing_secret.down.sql
-- Rollback per-endpoint outbound signing secret.
ALTER TABLE dsp_endpoint
  DROP COLUMN signing_secret;
