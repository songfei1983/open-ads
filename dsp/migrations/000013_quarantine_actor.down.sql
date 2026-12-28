DELIMITER //
-- Do not discard attribution during application rollback.
IF EXISTS (SELECT 1 FROM dsp_notice_quarantine WHERE resolution_principal IS NOT NULL) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'quarantine attribution must be retained';
END IF//
DELIMITER ;
ALTER TABLE dsp_notice_quarantine DROP COLUMN IF EXISTS resolution_principal;
