CREATE TABLE grant_request (
  tenant_id BINARY(16) NOT NULL,
  request_key BINARY(16) NOT NULL,
  digest BINARY(32) NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  actor_id BINARY(16) NOT NULL,
  membership_id BINARY(16) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  confirmed_by BINARY(16),
  binding_id BINARY(16),
  PRIMARY KEY (tenant_id,request_key),
  CHECK ((confirmed_by IS NULL) = (binding_id IS NULL)),
  CHECK (confirmed_by <> actor_id),
  FOREIGN KEY (tenant_id,actor_id) REFERENCES principal(tenant_id,id),
  FOREIGN KEY (tenant_id,membership_id) REFERENCES membership(tenant_id,id),
  FOREIGN KEY (tenant_id,confirmed_by) REFERENCES principal(tenant_id,id),
  FOREIGN KEY (tenant_id,binding_id) REFERENCES role_binding(tenant_id,id)
) ENGINE=InnoDB;
