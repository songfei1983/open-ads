-- Isolated frequency_supply only. No subject, raw event token or payment credential.
CREATE TABLE fc_acceptance (
 tenant_id BINARY(16), event_id BINARY(16), opportunity BINARY(16) NOT NULL,
 hold_ref BINARY(32) NOT NULL, gen BIGINT UNSIGNED NOT NULL, policy_ver BIGINT UNSIGNED NOT NULL,
 auction_id VARBINARY(255) NOT NULL, imp_id VARBINARY(255) NOT NULL, bid_id VARBINARY(255) NOT NULL,
 binding BINARY(32) NOT NULL, accepted_ns BIGINT NOT NULL, deadline_ns BIGINT NOT NULL,
 PRIMARY KEY(tenant_id,event_id), UNIQUE(tenant_id,opportunity), UNIQUE(tenant_id,hold_ref),
 CHECK(accepted_ns<deadline_ns AND gen>0 AND policy_ver>0)
) ENGINE=InnoDB;

-- The synthetic authority must register before exposing a token.
CREATE TABLE fc_gate (
 tenant_id BINARY(16), opportunity BINARY(16), hold_ref BINARY(32) NOT NULL,
 source_key BINARY(32) NOT NULL, binding BINARY(32) NOT NULL, scope_hash BINARY(32) NOT NULL,
 gen BIGINT UNSIGNED NOT NULL, policy_ver BIGINT UNSIGNED NOT NULL,
 issued_ns BIGINT NOT NULL, latest_ns BIGINT NOT NULL, deadline_ns BIGINT NOT NULL, upper_ns BIGINT NOT NULL,
 closed_ns BIGINT NULL, writer BIGINT UNSIGNED NULL,
 PRIMARY KEY(tenant_id,opportunity), UNIQUE(tenant_id,source_key), UNIQUE(tenant_id,hold_ref),
 CHECK(issued_ns<=latest_ns AND latest_ns<deadline_ns AND deadline_ns<=upper_ns),
 CHECK(closed_ns IS NULL OR (closed_ns>=deadline_ns AND writer IS NULL))
) ENGINE=InnoDB;

DELIMITER //
CREATE TRIGGER frequency_registered BEFORE INSERT ON ssp_delivery_event FOR EACH ROW
BEGIN
 DECLARE permitted BOOLEAN DEFAULT TRUE;
 SELECT closed_ns IS NULL AND COALESCE(writer,0)=CONNECTION_ID() INTO permitted
 FROM fc_gate WHERE tenant_id=NEW.tenant_id AND source_key=NEW.source_event_key FOR UPDATE;
 IF NOT permitted THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='registered opportunity requires frequency transaction'; END IF;
END//
DELIMITER ;
