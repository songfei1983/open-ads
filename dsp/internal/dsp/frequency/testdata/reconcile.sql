-- Isolated frequency_live only, after DSP migrations and attempt.sql.
-- No retirement watermark exists yet. Never release or renew these dedicated
-- grants, even via ordinary grace-period reclamation or a stale supervisor.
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
