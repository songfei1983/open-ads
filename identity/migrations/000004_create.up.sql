CREATE TABLE creation_receipt (
  tenant_id BINARY(16) NOT NULL,
  actor_id BINARY(16) NOT NULL,
  request_key BINARY(16) NOT NULL,
  request_digest BINARY(32) NOT NULL,
  resource_id BINARY(16) NOT NULL,
  PRIMARY KEY (tenant_id,actor_id,request_key),
  FOREIGN KEY (tenant_id,actor_id) REFERENCES principal(tenant_id,id)
) ENGINE=InnoDB;
