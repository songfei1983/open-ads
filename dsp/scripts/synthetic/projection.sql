-- Analysis-only, per-order progress. The authoritative dsp_conversion rows
-- remain immutable cumulative snapshots. No payment or settlement writes.
CREATE TABLE synthetic_stream (
 tenant_id BINARY(16) PRIMARY KEY,
 tail BIGINT UNSIGNED NOT NULL,
 ack BIGINT UNSIGNED NOT NULL DEFAULT 0,
 revision BIGINT UNSIGNED NOT NULL DEFAULT 0,
 sealed_start DATETIME(6) NULL,
 sealed_end DATETIME(6) NULL,
 sealed_revision BIGINT UNSIGNED NULL,
 sealed_tail BIGINT UNSIGNED NULL,
 CHECK (ack<=tail)
) ENGINE=InnoDB;
CREATE TABLE synthetic_event_outbox (
 tenant_id BINARY(16) NOT NULL,
 seq BIGINT UNSIGNED NOT NULL,
 event_id BINARY(32) NOT NULL,
 payload BLOB NOT NULL,
 digest BINARY(32) NOT NULL,
 state ENUM('pending','acked','quarantined') NOT NULL DEFAULT 'pending',
 PRIMARY KEY (tenant_id,seq),
 UNIQUE (tenant_id,event_id)
) ENGINE=InnoDB;
CREATE TABLE synthetic_order (
 tenant_id BINARY(16) NOT NULL,
 conversion_id BINARY(32) NOT NULL,
 high_version INT UNSIGNED NOT NULL,
 refunded BIGINT NOT NULL,
 PRIMARY KEY(tenant_id,conversion_id)
) ENGINE=InnoDB;

DELIMITER //
CREATE PROCEDURE synthetic_emit(
 IN t BINARY(16), IN purchase BINARY(32), IN version_no INT UNSIGNED,
 IN amount BIGINT, IN cur CHAR(3), IN occurred DATETIME(6), IN received DATETIME(6))
BEGIN
 DECLARE body BLOB;
 DECLARE eid BINARY(32);
 SET eid=IF(amount>0,purchase,UNHEX(SHA2(CONCAT('refund/v1/',HEX(purchase),'/',version_no),256)));
 SET body=JSON_OBJECT('schema_version',1,'source','dsp','tenant',LOWER(HEX(t)),
   'event_id',LOWER(HEX(eid)),'event_type',IF(amount>0,'conversion','refund'),
   'auction_id',NULL,'imp_id',NULL,'bid_id',NULL,'currency',cur,'amount_micros',CAST(amount AS SIGNED),
   'occurred_at',DATE_FORMAT(occurred,'%Y-%m-%dT%H:%i:%s.%fZ'),
   'received_at',DATE_FORMAT(received,'%Y-%m-%dT%H:%i:%s.%fZ'),
   'config_version',NULL,'policy_version',NULL,'model_version',NULL,
   'experiment_version',NULL,'consent_decision_ref',NULL,'synthetic',JSON_EXTRACT('true','$'));
 IF amount<0 THEN
  SET body=JSON_SET(body,'$.conversion_event_id',LOWER(HEX(purchase)));
 END IF;
 INSERT INTO synthetic_stream(tenant_id,tail) VALUES(t,1)
   ON DUPLICATE KEY UPDATE tail=tail+1;
 INSERT INTO synthetic_event_outbox(tenant_id,seq,event_id,payload,digest)
   SELECT t,tail,eid,body,UNHEX(SHA2(body,256)) FROM synthetic_stream WHERE tenant_id=t;
END//

CREATE TRIGGER synthetic_conversion AFTER INSERT ON dsp_conversion
FOR EACH ROW
BEGIN
 DECLARE purchase BINARY(32);
 DECLARE previous_version INT UNSIGNED;
 DECLARE previous_refund BIGINT;
 SET purchase=UNHEX(SHA2(CONCAT('conversion/v1/',HEX(NEW.advertiser_id),'/',HEX(NEW.order_key)),256));
 INSERT INTO synthetic_order VALUES(NEW.tenant_id,purchase,0,0)
 ON DUPLICATE KEY UPDATE high_version=high_version;
 SELECT high_version,refunded INTO previous_version,previous_refund FROM synthetic_order
  WHERE tenant_id=NEW.tenant_id AND conversion_id=purchase FOR UPDATE;
 IF previous_version=0 THEN
  CALL synthetic_emit(NEW.tenant_id,purchase,NEW.event_version,NEW.gross_micros,
    NEW.currency,NEW.purchased_at,NEW.received_at);
 END IF;
 IF NEW.event_version>previous_version THEN
  IF NEW.refunded_micros>previous_refund THEN
   -- Refund time is the observation time. The upstream snapshot only has
   -- purchase time and receipt time, not a separate merchant refund clock.
   CALL synthetic_emit(NEW.tenant_id,purchase,NEW.event_version,previous_refund-NEW.refunded_micros,
     NEW.currency,NEW.received_at,NEW.received_at);
  END IF;
  UPDATE synthetic_order SET high_version=NEW.event_version,refunded=NEW.refunded_micros
   WHERE tenant_id=NEW.tenant_id AND conversion_id=purchase;
 END IF;
 -- Invalidate even when a late lower version does not emit a new delta.
 UPDATE synthetic_stream SET revision=revision+1, sealed_start=NULL, sealed_end=NULL,
    sealed_revision=NULL, sealed_tail=NULL WHERE tenant_id=NEW.tenant_id;
END//
DELIMITER ;
