ALTER TABLE dsp_vast_creative
  ADD COLUMN IF NOT EXISTS version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS published_version BIGINT UNSIGNED NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS published_payload LONGTEXT NULL;
-- Preserve the existing catalog as the initial published revision on upgrade.
UPDATE dsp_vast_creative SET published_version=version,
  published_payload=JSON_OBJECT('id',creative_id,'title',title,'media_url',media_url,
    'impression_url',impression_url,'click_url',click_url,'width',width_px,
    'height',height_px,'duration_seconds',duration_seconds,'line_item_id',COALESCE(line_item_id,''))
WHERE published_version=0 AND published_payload IS NULL;
