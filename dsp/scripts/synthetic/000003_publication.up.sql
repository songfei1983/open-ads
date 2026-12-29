-- Only for an isolated demand primary with no delivery worker.
CREATE TABLE synthetic_campaign_review (
 tenant_id BINARY(16) NOT NULL,
 advertiser_id BINARY(16) NOT NULL,
 campaign_id BINARY(16) NOT NULL,
 version BIGINT UNSIGNED NOT NULL,
 asset_id BINARY(16) NOT NULL,
 digest BINARY(32) NOT NULL,
 reviewer_id BINARY(16) NOT NULL,
 epoch BIGINT UNSIGNED NOT NULL,
 decision ENUM('approved','rejected') NOT NULL,
 reviewed_at DATETIME(6) NOT NULL,
 PRIMARY KEY (tenant_id,campaign_id,version,epoch),
 FOREIGN KEY (tenant_id,campaign_id) REFERENCES synthetic_campaign_receipt(tenant_id,campaign_id),
 FOREIGN KEY (tenant_id,asset_id) REFERENCES synthetic_upload_receipt(tenant_id,asset_id)
) ENGINE=InnoDB;
CREATE TABLE synthetic_publish_receipt (
 tenant_id BINARY(16) NOT NULL,
 advertiser_id BINARY(16) NOT NULL,
 campaign_id BINARY(16) NOT NULL,
 version BIGINT UNSIGNED NOT NULL,
 asset_id BINARY(16) NOT NULL,
 actor_id BINARY(16) NOT NULL,
 epoch BIGINT UNSIGNED NOT NULL,
 request_key BINARY(16) NOT NULL,
 event_id BINARY(16) NOT NULL,
 created_at DATETIME(6) NOT NULL,
 PRIMARY KEY(tenant_id,advertiser_id,actor_id,request_key),
 UNIQUE(tenant_id,campaign_id,version),
 FOREIGN KEY (tenant_id,campaign_id,version,epoch) REFERENCES synthetic_campaign_review(tenant_id,campaign_id,version,epoch)
) ENGINE=InnoDB;
