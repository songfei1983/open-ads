-- Isolated synthetic storage only. No authorization decisions or ledger writes.
-- Versions 1..4 encode pending, decided, appealed, closed. Subject is immutable.
CREATE TABLE synthetic_ticket (
 tenant_id BINARY(16) NOT NULL,
 ticket_id BINARY(16) NOT NULL,
 property_id BINARY(16) NOT NULL,
 publisher_id BINARY(16) NOT NULL,
 advertiser_id BINARY(16) NOT NULL,
 evidence BINARY(16) NOT NULL,
 rule_version BIGINT UNSIGNED NOT NULL CHECK (rule_version > 0),
 policy_version BIGINT UNSIGNED NOT NULL CHECK (policy_version > 0),
 version TINYINT UNSIGNED NOT NULL DEFAULT 1 CHECK (version BETWEEN 1 AND 4),
 PRIMARY KEY (tenant_id,ticket_id),
 CHECK (publisher_id <> advertiser_id)
) ENGINE=InnoDB;

-- One immutable row doubles as receipt and audit. Replay requires a fresh
-- authorization and comparison of the full command and principal by the caller.
CREATE TABLE synthetic_ticket_action (
 tenant_id BINARY(16) NOT NULL,
 ticket_id BINARY(16) NOT NULL,
 version TINYINT UNSIGNED NOT NULL,
 result VARBINARY(8) NOT NULL,
 request_id BINARY(16) NOT NULL,
 evidence BINARY(16) NOT NULL,
 actor BINARY(16) NOT NULL,
 membership BINARY(16) NOT NULL,
 epoch BIGINT UNSIGNED NOT NULL CHECK (epoch > 0),
 observed_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
 PRIMARY KEY (tenant_id,ticket_id,version),
 UNIQUE (tenant_id,ticket_id,request_id),
 UNIQUE (tenant_id,ticket_id,actor),
 FOREIGN KEY (tenant_id,ticket_id) REFERENCES synthetic_ticket(tenant_id,ticket_id),
 CHECK ((version IN (2,4) AND result IN ('allow','block')) OR (version=3 AND result='review'))
) ENGINE=InnoDB;

DELIMITER //
CREATE TRIGGER ticket_open BEFORE INSERT ON synthetic_ticket FOR EACH ROW
BEGIN
 IF NEW.version <> 1 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='pending only'; END IF;
END//
CREATE TRIGGER ticket_subject BEFORE UPDATE ON synthetic_ticket FOR EACH ROW
BEGIN
 IF NEW.version <> OLD.version+1 OR NEW.tenant_id <> OLD.tenant_id OR NEW.ticket_id <> OLD.ticket_id
 OR NEW.property_id <> OLD.property_id OR NEW.publisher_id <> OLD.publisher_id
 OR NEW.advertiser_id <> OLD.advertiser_id OR NEW.evidence <> OLD.evidence
 OR NEW.rule_version <> OLD.rule_version OR NEW.policy_version <> OLD.policy_version OR NOT EXISTS (
 SELECT 1 FROM synthetic_ticket_action a WHERE a.tenant_id=OLD.tenant_id
 AND a.ticket_id=OLD.ticket_id AND a.version=NEW.version) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable subject';
 END IF;
END//
-- Advance only after a successful insert. Even INSERT IGNORE on a duplicate
-- must never advance the cursor. Application callers must not update it directly.
CREATE TRIGGER ticket_step AFTER INSERT ON synthetic_ticket_action FOR EACH ROW
BEGIN
 UPDATE synthetic_ticket SET version=NEW.version
 WHERE tenant_id=NEW.tenant_id AND ticket_id=NEW.ticket_id AND version+1=NEW.version;
 IF ROW_COUNT() <> 1 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stale ticket'; END IF;
END//
CREATE TRIGGER ticket_clock BEFORE INSERT ON synthetic_ticket_action FOR EACH ROW
 SET NEW.observed_at=UTC_TIMESTAMP(6)//
CREATE TRIGGER ticket_keep BEFORE DELETE ON synthetic_ticket_action FOR EACH ROW
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable action'//
CREATE TRIGGER ticket_freeze BEFORE UPDATE ON synthetic_ticket_action FOR EACH ROW
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable action'//
DELIMITER ;
