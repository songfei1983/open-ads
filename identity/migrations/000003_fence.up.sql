-- The synthetic cohort is fixed: supply and demand. No implicit activation.
CREATE TABLE fence_release (
  tenant_id BINARY(16) PRIMARY KEY,
  released_epoch BIGINT UNSIGNED NOT NULL CHECK (released_epoch > 0),
  FOREIGN KEY (tenant_id) REFERENCES tenant(tenant_id)
) ENGINE=InnoDB;
