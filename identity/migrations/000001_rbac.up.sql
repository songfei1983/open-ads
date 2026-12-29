-- Dedicated identity database only. No grants or default accounts.
CREATE TABLE tenant (
  tenant_id BINARY(16) PRIMARY KEY,
  epoch BIGINT UNSIGNED NOT NULL DEFAULT 1 CHECK (epoch > 0)
) ENGINE=InnoDB;

CREATE TABLE organization (
  tenant_id BINARY(16) NOT NULL,
  id BINARY(16) NOT NULL,
  parent_id BINARY(16),
  name VARCHAR(128) NOT NULL CHECK (CHAR_LENGTH(TRIM(name)) > 0),
  kind VARCHAR(16) NOT NULL CHECK (kind IN ('agency','advertiser','publisher')),
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  revoked_at DATETIME(6),
  PRIMARY KEY (tenant_id,id),
  FOREIGN KEY (tenant_id) REFERENCES tenant(tenant_id),
  FOREIGN KEY (tenant_id,parent_id) REFERENCES organization(tenant_id,id),
  CHECK (id <> parent_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin;

CREATE TABLE principal (
  tenant_id BINARY(16) NOT NULL,
  id BINARY(16) NOT NULL,
  kind VARCHAR(8) NOT NULL CHECK (kind IN ('human','service')),
  revoked_at DATETIME(6),
  PRIMARY KEY (tenant_id,id),
  UNIQUE (tenant_id,id,kind),
  FOREIGN KEY (tenant_id) REFERENCES tenant(tenant_id)
) ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin;

CREATE TABLE service_account (
  tenant_id BINARY(16) NOT NULL,
  principal_id BINARY(16) NOT NULL,
  kind VARCHAR(8) NOT NULL DEFAULT 'service' CHECK (kind='service'),
  revoked_at DATETIME(6),
  PRIMARY KEY (tenant_id,principal_id),
  FOREIGN KEY (tenant_id,principal_id,kind) REFERENCES principal(tenant_id,id,kind)
) ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin;

CREATE TABLE membership (
  tenant_id BINARY(16) NOT NULL,
  id BINARY(16) NOT NULL,
  principal_id BINARY(16) NOT NULL,
  organization_id BINARY(16) NOT NULL,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  revoked_at DATETIME(6),
  PRIMARY KEY (tenant_id,id),
  FOREIGN KEY (tenant_id,principal_id) REFERENCES principal(tenant_id,id),
  FOREIGN KEY (tenant_id,organization_id) REFERENCES organization(tenant_id,id)
) ENGINE=InnoDB;

CREATE TABLE role_binding (
  tenant_id BINARY(16) NOT NULL,
  id BINARY(16) NOT NULL,
  membership_id BINARY(16) NOT NULL,
  role_name VARCHAR(32) NOT NULL,
  scope_type VARCHAR(16) NOT NULL,
  scope_id BINARY(16) NOT NULL,
  target_org BINARY(16) AS (IF(scope_type='tenant',NULL,scope_id)) PERSISTENT,
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  revoked_at DATETIME(6),
  PRIMARY KEY (tenant_id,id),
  FOREIGN KEY (tenant_id,membership_id) REFERENCES membership(tenant_id,id),
  FOREIGN KEY (tenant_id,target_org) REFERENCES organization(tenant_id,id),
  CHECK ((scope_type='tenant' AND role_name='tenant_admin' AND scope_id=tenant_id)
      OR (scope_type='organization' AND role_name IN ('finance','readonly'))
      OR (scope_type='advertiser' AND role_name IN ('agency_operator','advertiser_operator','reviewer'))
      OR (scope_type='publisher' AND role_name='publisher_operator'))
) ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin;

CREATE TABLE audit_event (
  tenant_id BINARY(16) NOT NULL,
  id BINARY(16) NOT NULL,
  actor_id BINARY(16) NOT NULL,
  request_id BINARY(16) NOT NULL,
  action_name VARCHAR(64) NOT NULL,
  resource_type VARCHAR(32) NOT NULL,
  resource_id BINARY(16) NOT NULL,
  policy_version BIGINT UNSIGNED NOT NULL,
  outcome VARCHAR(8) NOT NULL CHECK (outcome IN ('allow','deny')),
  change_kind VARCHAR(16) NOT NULL CHECK (change_kind IN ('none','create','revoke','approve')),
  occurred_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id,id),
  KEY (tenant_id,request_id),
  FOREIGN KEY (tenant_id,actor_id) REFERENCES principal(tenant_id,id)
) ENGINE=InnoDB DEFAULT CHARSET=ascii COLLATE=ascii_bin;
