DELIMITER //
IF EXISTS (SELECT 1 FROM payment_decision) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain synthetic decision evidence';
END IF//
DELIMITER ;
DROP TABLE payment_decision;
