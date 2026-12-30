-- Disposable qualitylive database only. No ledger writes or cascade.
CREATE TABLE synthetic_web_sample (
 tenant_id BINARY(16) NOT NULL,
 property_id BINARY(16) NOT NULL,
 event_ref BINARY(16) NOT NULL,
 measurement_id BINARY(16) NOT NULL,
 policy_version BIGINT UNSIGNED NOT NULL,
 observed_at DATETIME(6) NOT NULL,
 expires_at DATETIME(6) NOT NULL,
 state VARCHAR(20) NOT NULL,
 reason VARCHAR(32) NOT NULL,
 PRIMARY KEY (tenant_id, event_ref),
 UNIQUE KEY (tenant_id, measurement_id),
 FOREIGN KEY (tenant_id,event_ref) REFERENCES ssp_delivery_event(tenant_id,event_id)
) ENGINE=InnoDB;
