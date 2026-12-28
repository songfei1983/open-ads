-- Synthetic DSP database only. Never part of the default bootstrap.
CREATE TABLE synthetic_campaign_receipt (
  tenant_id BINARY(16) NOT NULL,
  advertiser_id BINARY(16) NOT NULL,
  actor_id BINARY(16) NOT NULL,
  request_key BINARY(16) NOT NULL,
  campaign_id BINARY(16) NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id,advertiser_id,actor_id,request_key),
  UNIQUE (tenant_id,campaign_id),
  FOREIGN KEY (tenant_id,campaign_id) REFERENCES campaign(tenant_id,campaign_id),
  FOREIGN KEY (tenant_id,advertiser_id) REFERENCES advertiser(tenant_id,advertiser_id)
) ENGINE=InnoDB;
