-- Seed the tenant used by the development Compose configuration and CI smoke.
USE dsp_db;
INSERT IGNORE INTO tenant
  (tenant_id, display_name, status, default_currency, created_at, updated_at, version)
VALUES
  (UNHEX('00000000000000000000000000000001'), 'Sandbox', 'active', 'USD', UTC_TIMESTAMP(6), UTC_TIMESTAMP(6), 1);
