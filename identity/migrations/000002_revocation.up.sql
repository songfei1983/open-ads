-- A single pending request per immutable grant. Final history stays in audit_event.
CREATE TABLE pending_revocation (
  tenant_id BINARY(16) NOT NULL,
  binding_id BINARY(16) NOT NULL,
  binding_version BIGINT UNSIGNED NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  actor_id BINARY(16) NOT NULL,
  membership_id BINARY(16) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id,binding_id),
  FOREIGN KEY (tenant_id,binding_id) REFERENCES role_binding(tenant_id,id),
  FOREIGN KEY (tenant_id,actor_id) REFERENCES principal(tenant_id,id),
  FOREIGN KEY (tenant_id,membership_id) REFERENCES membership(tenant_id,id)
) ENGINE=InnoDB;
