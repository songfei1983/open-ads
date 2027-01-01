-- Disposable budgetpair only. One attempt, never a budget ledger.
CREATE TABLE fc_attempt (
 tenant BINARY(16), opportunity BINARY(16), auction BINARY(16) NOT NULL,
 imp BINARY(16) NOT NULL, bid BINARY(16) NOT NULL, reservation VARBINARY(64) NOT NULL,
 hold_digest BINARY(32) NOT NULL, ticket BINARY(32) NOT NULL,
 risk BIGINT NOT NULL CHECK(risk>0), receipt BINARY(32), seal BINARY(32),
 phase ENUM('pending','ready','sealed') NOT NULL DEFAULT 'pending',
 PRIMARY KEY(tenant,opportunity), UNIQUE(tenant,auction,imp), UNIQUE(tenant,bid),
 UNIQUE(reservation), UNIQUE(tenant,ticket),
 CHECK((phase='sealed')=(seal IS NOT NULL)),
 CHECK(phase='pending' OR receipt IS NOT NULL)
) ENGINE=InnoDB;
DELIMITER //
CREATE TRIGGER fc_attempt_immutable BEFORE UPDATE ON fc_attempt FOR EACH ROW
BEGIN
 IF OLD.phase<>'pending' OR NEW.tenant<>OLD.tenant OR NEW.opportunity<>OLD.opportunity
 OR NEW.auction<>OLD.auction OR NEW.imp<>OLD.imp OR NEW.bid<>OLD.bid
 OR NEW.reservation<>OLD.reservation OR NEW.hold_digest<>OLD.hold_digest
 OR NEW.ticket<>OLD.ticket OR NEW.risk<>OLD.risk
 OR (OLD.receipt IS NOT NULL AND NOT (NEW.receipt <=> OLD.receipt))
 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable attempt'; END IF;
END//
CREATE TRIGGER fc_attempt_preserve BEFORE DELETE ON fc_attempt FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='attempt deletion prohibited'//
DELIMITER ;

-- DSP-only allocation before DMP registration. No budget or consent authority.
CREATE TABLE fc_prepared (
 line_id BINARY(16) NOT NULL,
 tenant BINARY(16), opportunity BINARY(16), reservation VARBINARY(64) NOT NULL,
 hold_digest BINARY(32) NOT NULL, risk BIGINT NOT NULL CHECK(risk>0),
 PRIMARY KEY(tenant,opportunity), UNIQUE(reservation), UNIQUE(hold_digest)
) ENGINE=InnoDB;
CREATE TRIGGER fc_prepared_fixed BEFORE UPDATE ON fc_prepared FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable plan';
CREATE TRIGGER fc_prepared_keep BEFORE DELETE ON fc_prepared FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='plan deletion prohibited';

-- One dispatch ever, including when the Valkey response is unknown.
CREATE TABLE fc_return_intent (
 reservation VARBINARY(64) PRIMARY KEY, seal BINARY(32) NOT NULL UNIQUE,
 FOREIGN KEY(reservation) REFERENCES fc_attempt(reservation)
) ENGINE=InnoDB;
CREATE TRIGGER fc_return_fixed BEFORE UPDATE ON fc_return_intent FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable return';
CREATE TRIGGER fc_return_keep BEFORE DELETE ON fc_return_intent FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='return deletion prohibited';

-- Irreversible dispatch authorization, not evidence of receipt or a win.
CREATE TABLE fc_issue (
 tenant BINARY(16), opportunity BINARY(16), bid BINARY(16) NOT NULL,
 reservation VARBINARY(64) NOT NULL UNIQUE, ticket BINARY(32) NOT NULL,
 receipt BINARY(32) NOT NULL, request_hash BINARY(32) NOT NULL,
 issued_at DATETIME(6) NOT NULL,
 PRIMARY KEY(tenant,opportunity), UNIQUE(tenant,bid), UNIQUE(tenant,ticket),
 FOREIGN KEY(tenant,opportunity) REFERENCES fc_attempt(tenant,opportunity)
) ENGINE=InnoDB;
CREATE TRIGGER fc_issue_fixed BEFORE UPDATE ON fc_issue FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable issue';
CREATE TRIGGER fc_issue_keep BEFORE DELETE ON fc_issue FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='issue deletion prohibited';
