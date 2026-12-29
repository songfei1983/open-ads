-- Synthetic policy evidence only. Never a ledger, payment order or capability.
CREATE TABLE payment_decision (
  tenant_id BINARY(16) NOT NULL,
  decision_id BINARY(16) NOT NULL,
  organization_id BINARY(16) NOT NULL,
  subject_version BIGINT UNSIGNED NOT NULL CHECK (subject_version > 0),
  digest BINARY(32) NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  proposer BINARY(16) NOT NULL,
  membership_id BINARY(16) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  reviewer BINARY(16),
  PRIMARY KEY (tenant_id,decision_id),
  CHECK (reviewer <> proposer),
  FOREIGN KEY (tenant_id,organization_id) REFERENCES organization(tenant_id,id),
  FOREIGN KEY (tenant_id,proposer) REFERENCES principal(tenant_id,id),
  FOREIGN KEY (tenant_id,membership_id) REFERENCES membership(tenant_id,id),
  FOREIGN KEY (tenant_id,reviewer) REFERENCES principal(tenant_id,id)
) ENGINE=InnoDB;
