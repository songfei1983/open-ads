DELIMITER //
IF EXISTS (SELECT 1 FROM creation_receipt) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain creation receipts';
END IF//
DELIMITER ;
DROP TABLE creation_receipt;
