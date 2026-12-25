-- Migration: 000011_ssp_dsp_partner_guard.up.sql
-- Description: Per-DSP-endpoint source IP allowlist and QPS quota for the
-- signed partner creative API. Zero/empty means unrestricted.
ALTER TABLE dsp_endpoint
  ADD COLUMN partner_qps_limit INT UNSIGNED NOT NULL DEFAULT 0 AFTER qps_limit,
  ADD COLUMN partner_allowed_cidrs JSON NULL AFTER partner_qps_limit;
