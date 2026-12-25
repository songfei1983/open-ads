-- Migration: 000010_ssp_dsp_qps_limit.up.sql
-- Description: Per-DSP-endpoint outbound bid request QPS quota (0 = unlimited).
ALTER TABLE dsp_endpoint
  ADD COLUMN qps_limit INT UNSIGNED NOT NULL DEFAULT 0 AFTER timeout_ms;
