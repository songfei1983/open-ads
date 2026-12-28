-- Offline rollback only. All child rows require a tenant.
DELIMITER //
IF EXISTS (SELECT 1 FROM tenant) THEN
  SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='retain identity history and revocations';
END IF//
DELIMITER ;
DROP TABLE audit_event, role_binding, membership, service_account, principal, organization, tenant;
