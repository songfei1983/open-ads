-- Migration: 000010_ssp_dsp_qps_limit.down.sql
-- Rollback the per-endpoint bid QPS quota column.
ALTER TABLE dsp_endpoint
  DROP COLUMN qps_limit;
