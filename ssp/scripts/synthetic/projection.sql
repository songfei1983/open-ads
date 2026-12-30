-- Disposable SSP database only. Sequence assignment serializes per tenant
-- in the same transaction as the source rows, so rollbacks leave no gaps.
CREATE TABLE synthetic_stream (
 tenant_id BINARY(16) PRIMARY KEY,
 tail BIGINT UNSIGNED NOT NULL,
 ack BIGINT UNSIGNED NOT NULL DEFAULT 0,
 CHECK (ack<=tail)
) ENGINE=InnoDB;

CREATE TABLE synthetic_event_outbox (
 tenant_id BINARY(16) NOT NULL,
 seq BIGINT UNSIGNED NOT NULL,
 event_id BINARY(16) NOT NULL,
 payload BLOB NOT NULL,
 digest BINARY(32) NOT NULL,
 state ENUM('pending','acked','quarantined') NOT NULL DEFAULT 'pending',
 PRIMARY KEY (tenant_id,seq),
 UNIQUE (tenant_id,event_id)
) ENGINE=InnoDB;

DELIMITER //
CREATE TRIGGER synthetic_enqueue AFTER INSERT ON publisher_payable_ledger
FOR EACH ROW
BEGIN
 DECLARE body BLOB;
 IF NEW.entry_type='billable' THEN
  SELECT JSON_OBJECT('schema_version',e.schema_version,'source','ssp',
    'tenant',LOWER(HEX(e.tenant_id)),'event_id',LOWER(HEX(e.event_id)),
    'event_type',e.event_type,'auction_id',e.auction_id,'imp_id',e.imp_id,'bid_id',e.bid_id,
    'currency',e.currency,'amount_micros',e.amount_micros,
    'occurred_at',DATE_FORMAT(e.occurred_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
    'received_at',DATE_FORMAT(e.received_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
    'config_version',NULL,'policy_version',NEW.publisher_policy_version,
    'experiment_version',NULL,'model_version',NULL,'consent_decision_ref',NULL,
    'synthetic',JSON_EXTRACT('true','$')) INTO body
  FROM ssp_delivery_event e WHERE e.tenant_id=NEW.tenant_id AND e.event_id=NEW.source_event_id;
  INSERT INTO synthetic_stream(tenant_id,tail) VALUES(NEW.tenant_id,1)
    ON DUPLICATE KEY UPDATE tail=tail+1;
  INSERT INTO synthetic_event_outbox(tenant_id,seq,event_id,payload,digest)
    SELECT NEW.tenant_id,tail,NEW.source_event_id,body,UNHEX(SHA2(body,256))
    FROM synthetic_stream WHERE tenant_id=NEW.tenant_id;
 END IF;
END//
DELIMITER ;
