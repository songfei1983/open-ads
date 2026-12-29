-- Disposable report fixture only. Preserve both immutable financial snapshots.
ALTER TABLE dsp_conversion MODIFY click_ref BINARY(16) NULL;
CREATE TABLE unlink_receipt (
 tenant_id BINARY(16) NOT NULL, advertiser_id BINARY(16) NOT NULL, order_key BINARY(32) NOT NULL,
 target BINARY(64) NOT NULL UNIQUE, claim VARBINARY(64) NOT NULL, proof BINARY(64) NOT NULL,
 PRIMARY KEY(tenant_id,advertiser_id,order_key)
) ENGINE=InnoDB;
DELIMITER //
CREATE TRIGGER no_relink BEFORE INSERT ON dsp_conversion FOR EACH ROW
BEGIN
 IF EXISTS(SELECT 1 FROM unlink_receipt WHERE tenant_id=NEW.tenant_id AND advertiser_id=NEW.advertiser_id AND order_key=NEW.order_key FOR UPDATE) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='withdrawn attribution';
 END IF;
END//
DELIMITER ;
