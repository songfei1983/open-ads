DELIMITER //
IF EXISTS (SELECT 1 FROM synthetic_campaign_receipt) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain synthetic campaign audit';
END IF//
DELIMITER ;
DROP TABLE synthetic_campaign_receipt;
