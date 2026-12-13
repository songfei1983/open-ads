-- Clicks may arrive before the impression. Only matched rows count towards CTR.
CREATE TABLE IF NOT EXISTS ssp_click (
  tenant_id BINARY(16) NOT NULL,
  impression_key BINARY(32) NOT NULL,
  click_ref BINARY(16) NOT NULL,
  clicked_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, impression_key),
  UNIQUE KEY uq_click_ref (tenant_id, click_ref),
  KEY idx_click_time (tenant_id, clicked_at)
) ENGINE=InnoDB;
