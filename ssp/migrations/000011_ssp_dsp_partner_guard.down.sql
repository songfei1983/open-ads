-- Migration: 000011_ssp_dsp_partner_guard.down.sql
-- Rollback the per-endpoint partner API source IP allowlist and QPS quota.
ALTER TABLE dsp_endpoint
  DROP COLUMN partner_allowed_cidrs,
  DROP COLUMN partner_qps_limit;
