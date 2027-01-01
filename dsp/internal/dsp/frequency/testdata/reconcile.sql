-- Isolated frequency_live only, after DSP migrations and attempt.sql.
-- No retirement watermark exists yet. Never release or renew these dedicated
-- grants, even via ordinary grace-period reclamation or a stale supervisor.
DELIMITER //
CREATE TRIGGER fc_runtime_pin BEFORE UPDATE ON budget_lease FOR EACH ROW
BEGIN
 IF OLD.owner_instance='frequency-pair' AND OLD.runtime_managed AND OLD.runtime_install_attempted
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
