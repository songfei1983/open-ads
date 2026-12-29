DELIMITER //
IF EXISTS (SELECT 1 FROM synthetic_delivery) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain synthetic delivery audit';
END IF//
DELIMITER ;
DROP TABLE synthetic_delivery;
