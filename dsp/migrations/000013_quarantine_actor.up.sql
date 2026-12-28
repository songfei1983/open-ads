-- Existing resolutions cannot be attributed retroactively.
ALTER TABLE dsp_notice_quarantine ADD COLUMN IF NOT EXISTS resolution_principal VARCHAR(64) NULL;
