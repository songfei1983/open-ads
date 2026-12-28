DELIMITER //
IF EXISTS (SELECT 1 FROM synthetic_placement_publish) THEN
 SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain inventory audit';
END IF//
DELIMITER ;
DROP TABLE synthetic_placement_publish;
