CREATE TABLE IF NOT EXISTS dsp_vast_creative (
  tenant_id BINARY(16) NOT NULL,
  creative_id CHAR(32) NOT NULL,
  title VARCHAR(128) NOT NULL,
  media_url TEXT NOT NULL,
  impression_url TEXT NOT NULL,
  click_url TEXT NOT NULL,
  width_px INT NOT NULL,
  height_px INT NOT NULL,
  duration_seconds INT NOT NULL,
  PRIMARY KEY (tenant_id, creative_id)
);
