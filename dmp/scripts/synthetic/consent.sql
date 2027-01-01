-- Disposable isolated primary only. One immutable lookup and optional disclosure per subject.
CREATE TABLE synthetic_consent (
 tenant VARBINARY(64) NOT NULL,
 subject_ref BINARY(64) NOT NULL,
 deny_epoch BIGINT UNSIGNED NOT NULL CHECK (deny_epoch > 0),
 deny_requested BOOLEAN NOT NULL DEFAULT FALSE,
 denied BOOLEAN NOT NULL DEFAULT FALSE,
 scope_bytes BLOB NULL,
 export_bytes BLOB NULL,
 export_until DATETIME(6) NULL,
 CHECK ((export_bytes IS NULL) = (export_until IS NULL)),
 measurement_bytes BLOB NULL,
 measurement_scope VARBINARY(64) NULL,
 paired_ticket BINARY(32) NULL,
 CHECK (paired_ticket IS NULL OR measurement_bytes IS NOT NULL),
 measurement_until DATETIME(6) NULL,
 disclosure_bytes BLOB NULL,
 disclosure_until DATETIME(6) NULL,
 lookup_ticket BINARY(32) NULL,
 expires_at DATETIME(6) NULL,
 PRIMARY KEY (tenant,subject_ref),
 CHECK ((measurement_bytes IS NULL) = (measurement_scope IS NULL)),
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

-- Checkpoint storage only. The adapter must compare the locked tombstone's
-- current epoch and authenticate the destination before confirming a task.
CREATE TABLE synthetic_withdrawal_task (
 tenant VARBINARY(64) NOT NULL CHECK (tenant REGEXP '^[a-z0-9-]{1,64}$'),
 subject_ref BINARY(64) NOT NULL CHECK (subject_ref REGEXP '^[0-9a-f]{64}$'),
 scope_digest VARBINARY(64) NOT NULL CHECK (scope_digest REGEXP '^[0-9a-f]{64}$'),
 deny_epoch BIGINT UNSIGNED NOT NULL CHECK (deny_epoch > 0),
 action VARBINARY(16) NOT NULL CHECK (action IN ('erase_metrics','unlink_order','revoke_export')),
 paired_ticket BINARY(32) NULL UNIQUE,
 paired_state ENUM('absent','ready','sending','delivered','cancelled') NULL,
 paired_hash BINARY(64) AS (SHA2(LOWER(HEX(paired_ticket)),256)) PERSISTENT,
 CHECK ((paired_ticket IS NULL) = (paired_state IS NULL)),
 CHECK (paired_ticket IS NULL OR action='erase_metrics'),
 claim_id VARBINARY(64) NULL,
 receipt BINARY(64) NULL,
 state VARBINARY(9) NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','confirmed')),
 PRIMARY KEY (tenant,subject_ref,scope_digest,deny_epoch,action),
 FOREIGN KEY (tenant,subject_ref) REFERENCES synthetic_consent(tenant,subject_ref)
) ENGINE=InnoDB;

-- Frequency-only children never confer permission without the live subject row.
CREATE TABLE synthetic_frequency_grant (
 tenant VARBINARY(64) NOT NULL,
 subject_ref BINARY(64) NOT NULL,
 opportunity BINARY(16) NOT NULL,
 hold_digest BINARY(32) NOT NULL,
 body_digest BINARY(32) NOT NULL,
 deny_epoch BIGINT UNSIGNED NOT NULL,
 scope_ticket BINARY(32) NOT NULL,
 expires_at DATETIME(6) NOT NULL,
 PRIMARY KEY (tenant,subject_ref,opportunity),
 UNIQUE (tenant,subject_ref,hold_digest),
 UNIQUE (tenant,subject_ref,scope_ticket),
 FOREIGN KEY (tenant,subject_ref) REFERENCES synthetic_consent(tenant,subject_ref)
) ENGINE=InnoDB;
CREATE TRIGGER frequency_grant_immutable BEFORE UPDATE ON synthetic_frequency_grant
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable opportunity';
CREATE TRIGGER frequency_grant_keep BEFORE DELETE ON synthetic_frequency_grant
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain opportunity until a retirement protocol exists';

-- Immutable withdrawal manifest. NULL means no handoff observed, never cancelled.
CREATE TABLE synthetic_frequency_drain (
 tenant VARBINARY(64) NOT NULL,
 subject_ref BINARY(64) NOT NULL,
 deny_epoch BIGINT UNSIGNED NOT NULL,
 opportunity BINARY(16) NOT NULL,
 scope_ticket BINARY(32) NOT NULL,
 handoff_state VARBINARY(16) NULL,
 PRIMARY KEY(tenant,subject_ref,deny_epoch,opportunity),
 UNIQUE(tenant,subject_ref,deny_epoch,scope_ticket),
 FOREIGN KEY(tenant,subject_ref,scope_ticket)
 REFERENCES synthetic_frequency_grant(tenant,subject_ref,scope_ticket)
) ENGINE=InnoDB;
CREATE TRIGGER frequency_drain_fixed BEFORE UPDATE ON synthetic_frequency_drain
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable withdrawal manifest';
CREATE TRIGGER frequency_drain_keep BEFORE DELETE ON synthetic_frequency_drain
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='withdrawal confirmation required';

-- Receiver closure is distinct from delivery. Only authenticated PUT replies
-- can append an observation for an existing withdrawal manifest entry.
CREATE TABLE synthetic_frequency_ack (
 tenant VARBINARY(64) NOT NULL,
 subject_ref BINARY(64) NOT NULL,
 deny_epoch BIGINT UNSIGNED NOT NULL,
 scope_ticket BINARY(32) NOT NULL,
 body_digest BINARY(32) NOT NULL,
 confirmed_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 PRIMARY KEY(tenant,subject_ref,deny_epoch,scope_ticket),
 FOREIGN KEY(tenant,subject_ref,deny_epoch,scope_ticket)
 REFERENCES synthetic_frequency_drain(tenant,subject_ref,deny_epoch,scope_ticket)
) ENGINE=InnoDB;
CREATE TRIGGER frequency_ack_fixed BEFORE UPDATE ON synthetic_frequency_ack
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable close acknowledgement';
CREATE TRIGGER frequency_ack_keep BEFORE DELETE ON synthetic_frequency_ack
 FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain close acknowledgement';
