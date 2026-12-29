-- Disposable isolated primary only. One immutable lookup and optional disclosure per subject.
CREATE TABLE synthetic_consent (
 tenant VARBINARY(64) NOT NULL,
 subject_ref BINARY(64) NOT NULL,
 deny_epoch BIGINT UNSIGNED NOT NULL CHECK (deny_epoch > 0),
 denied BOOLEAN NOT NULL DEFAULT FALSE,
 scope_bytes BLOB NULL,
 measurement_bytes BLOB NULL,
 measurement_until DATETIME(6) NULL,
 disclosure_bytes BLOB NULL,
 disclosure_until DATETIME(6) NULL,
 lookup_ticket BINARY(32) NULL,
 expires_at DATETIME(6) NULL,
 PRIMARY KEY (tenant,subject_ref),
 CHECK ((denied=0 AND scope_bytes IS NOT NULL AND expires_at IS NOT NULL)
     OR (denied=1 AND scope_bytes IS NULL AND expires_at IS NULL))
) ENGINE=InnoDB;

CREATE TABLE synthetic_handoff (
 tenant VARBINARY(64) NOT NULL,
 subject_ref BINARY(64) NOT NULL,
 ticket BINARY(32) NOT NULL,
 deadline DATETIME(6) NOT NULL,
 state ENUM('ready','sending','delivered','matched','cancelled') NOT NULL,
 PRIMARY KEY (tenant,subject_ref,ticket),
 FOREIGN KEY (tenant,subject_ref) REFERENCES synthetic_consent(tenant,subject_ref)
) ENGINE=InnoDB;
CREATE TABLE synthetic_receipt (id BINARY(64) PRIMARY KEY) ENGINE=InnoDB;
