-- Migration: 000007_ssp_dsp_signing_secret.up.sql
-- Description: Optional per-DSP endpoint outbound signing secret. When set it
-- overrides the global bid/callback signing secrets for that endpoint.
ALTER TABLE dsp_endpoint
  ADD COLUMN signing_secret VARBINARY(256) NULL AFTER callback_host_allowlist;
