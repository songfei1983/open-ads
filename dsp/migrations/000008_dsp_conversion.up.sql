-- Immutable order snapshots. Refund totals are cumulative, not incremental.
CREATE TABLE IF NOT EXISTS dsp_conversion (
  tenant_id BINARY(16) NOT NULL,
  advertiser_id BINARY(16) NOT NULL,
  order_key BINARY(32) NOT NULL,
  event_version INT UNSIGNED NOT NULL,
  click_ref BINARY(16) NOT NULL,
  purchased_at DATETIME(6) NOT NULL,
  currency CHAR(3) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  gross_micros BIGINT NOT NULL,
  refunded_micros BIGINT NOT NULL,
  received_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id,advertiser_id,order_key,event_version),
  KEY idx_conversion_click (tenant_id,advertiser_id,click_ref),
  CHECK (event_version > 0 AND gross_micros > 0 AND refunded_micros BETWEEN 0 AND gross_micros)
) ENGINE=InnoDB;
