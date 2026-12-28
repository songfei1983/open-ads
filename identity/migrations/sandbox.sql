-- Explicit opt-in for the synthetic tenant in 03-seed-sandbox-tenant.sql.
INSERT INTO tenant (tenant_id) VALUES (UNHEX('00000000000000000000000000000001'))
ON DUPLICATE KEY UPDATE tenant_id=VALUES(tenant_id);
