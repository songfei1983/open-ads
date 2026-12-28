DELIMITER //
IF EXISTS (SELECT 1 FROM synthetic_campaign_review) OR EXISTS (SELECT 1 FROM synthetic_publish_receipt) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain synthetic publication audit';
END IF//
DELIMITER ;
DROP TABLE synthetic_publish_receipt;
DROP TABLE synthetic_campaign_review;
