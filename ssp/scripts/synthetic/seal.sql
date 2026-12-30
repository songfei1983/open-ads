-- Explicitly loaded only by the isolated SSP projection runner.
ALTER TABLE synthetic_stream
 ADD revision BIGINT UNSIGNED NOT NULL DEFAULT 0,
 ADD sealed_start DATETIME(6) NULL,
 ADD sealed_end DATETIME(6) NULL,
 ADD sealed_revision BIGINT UNSIGNED NULL,
 ADD sealed_tail BIGINT UNSIGNED NULL;

DELIMITER //
CREATE PROCEDURE invalidate_supply(IN t BINARY(16), IN advance_tail INT)
BEGIN
 INSERT INTO synthetic_stream(tenant_id,tail,revision) VALUES(t,advance_tail,1)
 ON DUPLICATE KEY UPDATE tail=tail+advance_tail,revision=revision+1,
 sealed_start=NULL,sealed_end=NULL,sealed_revision=NULL,sealed_tail=NULL;
END//

-- The impression itself invalidates. The existing payable trigger advances
-- its event sequence later in this same transaction.
CREATE TRIGGER synthetic_impression_revision AFTER INSERT ON ssp_delivery_event
FOR EACH ROW
BEGIN
 IF NEW.event_type='impression' THEN
  CALL invalidate_supply(NEW.tenant_id,0);
 END IF;
END//

CREATE TRIGGER synthetic_click_revision AFTER INSERT ON ssp_click
FOR EACH ROW
BEGIN
 DECLARE eid BINARY(16);
 DECLARE body BLOB;
 SET eid=RANDOM_BYTES(16);
 SET body=JSON_OBJECT('schema_version',1,'source','ssp','tenant',LOWER(HEX(NEW.tenant_id)),
 'event_id',LOWER(HEX(eid)),'event_type','click','auction_id',NULL,'imp_id',NULL,'bid_id',NULL,
 'occurred_at',DATE_FORMAT(NEW.clicked_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'received_at',DATE_FORMAT(NEW.clicked_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'config_version',NULL,'policy_version',NULL,'experiment_version',NULL,'model_version',NULL,
 'consent_decision_ref',NULL,'synthetic',JSON_EXTRACT('true','$'));
 CALL invalidate_supply(NEW.tenant_id,1);
 INSERT INTO synthetic_event_outbox(tenant_id,seq,event_id,payload,digest)
 SELECT NEW.tenant_id,tail,eid,body,UNHEX(SHA2(body,256))
 FROM synthetic_stream WHERE tenant_id=NEW.tenant_id;
END//
DELIMITER ;
