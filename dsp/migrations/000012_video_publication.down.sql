ALTER TABLE dsp_vast_creative
  DROP COLUMN IF EXISTS published_payload,
  DROP COLUMN IF EXISTS published_version,
  DROP COLUMN IF EXISTS version;
