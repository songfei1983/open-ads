-- Dedicated synthetic demand primary. One immutable ownership and audit receipt
-- per successful upload. No entry is inserted into the v1 delivery registry.
CREATE TABLE synthetic_upload_receipt (
  tenant_id BINARY(16) NOT NULL,
  advertiser_id BINARY(16) NOT NULL,
  actor_id BINARY(16) NOT NULL,
  request_key BINARY(16) NOT NULL,
  asset_id BINARY(16) NOT NULL,
  epoch BIGINT UNSIGNED NOT NULL CHECK (epoch>0),
  asset_ref VARBINARY(128) NOT NULL,
  digest BINARY(32) NOT NULL,
  size_bytes BIGINT UNSIGNED NOT NULL,
  width_px SMALLINT UNSIGNED NOT NULL,
  height_px SMALLINT UNSIGNED NOT NULL,
  mime_type VARCHAR(32) NOT NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id,advertiser_id,actor_id,request_key),
  UNIQUE (tenant_id,asset_id),
  FOREIGN KEY (tenant_id,advertiser_id) REFERENCES advertiser(tenant_id,advertiser_id)
) ENGINE=InnoDB;
