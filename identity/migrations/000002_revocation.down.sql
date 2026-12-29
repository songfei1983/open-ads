DELIMITER //
IF EXISTS (SELECT 1 FROM pending_revocation) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain pending approvals';
END IF//
DELIMITER ;
DROP TABLE pending_revocation;
