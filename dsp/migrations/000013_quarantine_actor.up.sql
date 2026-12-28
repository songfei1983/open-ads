-- Existing resolutions cannot be attributed retroactively.
ALTER TABLE dsp_notice_quarantine ADD COLUMN IF NOT EXISTS resolved_by VARCHAR(64) NULL;
