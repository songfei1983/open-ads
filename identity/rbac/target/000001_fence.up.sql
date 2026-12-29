-- Apply separately to each synthetic target. Never create rows on a data request.
CREATE TABLE tenant_fence (
  tenant_id BINARY(16) PRIMARY KEY,
  target_name VARBINARY(16) NOT NULL CHECK (target_name IN ('supply','demand')),
  epoch BIGINT UNSIGNED NOT NULL CHECK (epoch>0)
) ENGINE=InnoDB;
