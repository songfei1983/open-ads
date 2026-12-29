-- Disposable synthetic control plane only. Not part of compose.
CREATE TABLE synthetic_placement_publish (
 tenant_id BINARY(16) NOT NULL,
 publisher_id BINARY(16) NOT NULL,
 placement_id BINARY(16) NOT NULL,
 expected_version BIGINT UNSIGNED NOT NULL,
 actor_id BINARY(16) NOT NULL,
 epoch BIGINT UNSIGNED NOT NULL,
 config_version VARCHAR(64) NOT NULL,
 created_at DATETIME(6) NOT NULL,
 PRIMARY KEY (tenant_id,placement_id,expected_version),
 FOREIGN KEY (tenant_id,placement_id) REFERENCES placement(tenant_id,placement_id),
 FOREIGN KEY (tenant_id,publisher_id) REFERENCES publisher(tenant_id,publisher_id)
) ENGINE=InnoDB;
