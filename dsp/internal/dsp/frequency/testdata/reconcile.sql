-- Isolated frequency_live only, after DSP migrations and attempt.sql.
-- Only the dedicated pair transaction can consume a stopped grant.
CREATE TABLE fc_worker_stop(
 tenant BINARY(16),reservation VARBINARY(64),daily BINARY(16) NOT NULL,lifetime BINARY(16) NOT NULL,
 terminal BINARY(32) NOT NULL,run_id BINARY(40) NOT NULL,source_event BINARY(16) NULL,
 PRIMARY KEY(tenant,reservation), UNIQUE(tenant,daily), UNIQUE(tenant,lifetime)
) ENGINE=InnoDB;
CREATE TABLE fc_retired(
 tenant BINARY(16),reservation VARBINARY(64),released BIGINT NOT NULL CHECK(released IN (93,100)),
 session_id BIGINT UNSIGNED NOT NULL,observed_at DATETIME(6) NOT NULL,
 PRIMARY KEY(tenant,reservation), FOREIGN KEY(tenant,reservation) REFERENCES fc_worker_stop(tenant,reservation)
) ENGINE=InnoDB;
CREATE TRIGGER fc_stop_fixed BEFORE UPDATE ON fc_worker_stop FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable stop';
CREATE TRIGGER fc_stop_keep BEFORE DELETE ON fc_worker_stop FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable stop';
CREATE TRIGGER fc_retired_fixed BEFORE UPDATE ON fc_retired FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable retirement';
CREATE TRIGGER fc_retired_keep BEFORE DELETE ON fc_retired FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable retirement';
-- Transient authorization inserted and removed in the settlement transaction.
CREATE TABLE fc_charge_gate (
 session_id BIGINT UNSIGNED PRIMARY KEY, tenant BINARY(16) NOT NULL,
 line_id BINARY(16) NOT NULL, daily BINARY(16) NOT NULL, lifetime BINARY(16) NOT NULL
) ENGINE=InnoDB;
DELIMITER //
CREATE TRIGGER fc_runtime_pin BEFORE UPDATE ON budget_lease FOR EACH ROW
BEGIN
 IF OLD.owner_instance='frequency-pair' AND OLD.runtime_managed AND OLD.runtime_install_attempted
 AND NOT (OLD.status='active' AND NEW.status='active' AND OLD.held_micros=100 AND NEW.held_micros=93
 AND NEW.tenant_id=OLD.tenant_id AND NEW.lease_id=OLD.lease_id AND NEW.line_item_id=OLD.line_item_id
 AND NEW.owner_instance=OLD.owner_instance AND NEW.budget_scope=OLD.budget_scope AND NEW.period_start=OLD.period_start
 AND NEW.runtime_managed AND NEW.runtime_install_attempted AND NEW.amount_micros=OLD.amount_micros
 AND EXISTS(SELECT 1 FROM fc_charge_gate g WHERE g.session_id=CONNECTION_ID() AND g.tenant=OLD.tenant_id
 AND g.line_id=OLD.line_item_id AND OLD.lease_id=IF(OLD.budget_scope='daily',g.daily,g.lifetime)))
 AND NOT (OLD.status='active' AND NEW.status='expired' AND NEW.held_micros=0
 AND NEW.tenant_id=OLD.tenant_id AND NEW.lease_id=OLD.lease_id AND NEW.line_item_id=OLD.line_item_id
 AND NEW.owner_instance=OLD.owner_instance AND NEW.budget_scope=OLD.budget_scope AND NEW.period_start=OLD.period_start
 AND NEW.runtime_managed AND NEW.runtime_install_attempted AND NEW.amount_micros=OLD.amount_micros
 AND EXISTS(SELECT 1 FROM fc_retired r JOIN fc_worker_stop w USING(tenant,reservation)
 WHERE r.tenant=OLD.tenant_id AND r.session_id=CONNECTION_ID() AND r.released=OLD.held_micros
 AND r.observed_at>=OLD.settlement_grace_until AND OLD.lease_id=IF(OLD.budget_scope='daily',w.daily,w.lifetime)))
 THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='dedicated grant pinned'; END IF;
END//
DELIMITER ;
CREATE TABLE fc_return_checkpoint(
 tenant BINARY(16) NOT NULL, reservation VARBINARY(64) PRIMARY KEY,
 seal BINARY(32) UNIQUE NOT NULL, generation BIGINT UNSIGNED NOT NULL,
 daily BINARY(16) NOT NULL, lifetime BINARY(16) NOT NULL,
 UNIQUE(tenant,daily), UNIQUE(tenant,lifetime),
 FOREIGN KEY(reservation) REFERENCES fc_return_intent(reservation),
 FOREIGN KEY(tenant,daily) REFERENCES budget_lease(tenant_id,lease_id),
 FOREIGN KEY(tenant,lifetime) REFERENCES budget_lease(tenant_id,lease_id)
) ENGINE=InnoDB;
CREATE TRIGGER fc_checkpoint_fixed BEFORE UPDATE ON fc_return_checkpoint FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable checkpoint';
CREATE TRIGGER fc_checkpoint_keep BEFORE DELETE ON fc_return_checkpoint FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='checkpoint deletion prohibited';

-- An observation, never an authorization to reclaim or reinstall funds.
CREATE TABLE fc_terminal_evidence(
 tenant BINARY(16) NOT NULL, reservation VARBINARY(64) PRIMARY KEY,
 opportunity BINARY(16) NOT NULL, generation BIGINT UNSIGNED NOT NULL, policy BIGINT UNSIGNED NOT NULL,
 hold_digest BINARY(32) NOT NULL, receipt BINARY(32) NOT NULL, terminal BINARY(32) NOT NULL,
 daily BINARY(16) NOT NULL, lifetime BINARY(16) NOT NULL, spent BIGINT NOT NULL CHECK(spent IN (0,7)),
 runtime_run BINARY(40) NOT NULL, not_before DATETIME(6) NOT NULL,
 UNIQUE(tenant,opportunity), UNIQUE(tenant,daily), UNIQUE(tenant,lifetime),
 FOREIGN KEY(tenant,opportunity) REFERENCES fc_attempt(tenant,opportunity),
 FOREIGN KEY(tenant,daily) REFERENCES budget_lease(tenant_id,lease_id),
 FOREIGN KEY(tenant,lifetime) REFERENCES budget_lease(tenant_id,lease_id)
) ENGINE=InnoDB;
CREATE TRIGGER fc_terminal_fixed BEFORE UPDATE ON fc_terminal_evidence FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='immutable terminal evidence';
CREATE TRIGGER fc_terminal_keep BEFORE DELETE ON fc_terminal_evidence FOR EACH ROW
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='terminal evidence deletion prohibited';
