DELIMITER //
IF EXISTS (SELECT 1 FROM synthetic_upload_receipt) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain synthetic upload audit';
END IF//
DELIMITER ;
DROP TABLE synthetic_upload_receipt;
