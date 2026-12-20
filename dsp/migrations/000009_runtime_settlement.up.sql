-- One round trip for two runtime scopes. The caller owns the transaction
-- and MUST roll back on any error or expired minimum grace deadline.
DELIMITER //
CREATE PROCEDURE settle_runtime_pair_v1(
  IN p_tenant BINARY(16), IN p_item BINARY(16),
  IN p_daily BINARY(16), IN p_lifetime BINARY(16),
  IN p_reservation BINARY(16), IN p_source BINARY(32),
  IN p_outcome VARCHAR(16), IN p_reserved BIGINT, IN p_actual BIGINT,
  IN p_currency CHAR(3), IN p_at DATETIME(6))
SQL SECURITY INVOKER
MODIFIES SQL DATA
BEGIN
  DECLARE v_scope VARCHAR(16) DEFAULT 'daily';
  DECLARE v_lease BINARY(16) DEFAULT p_daily;
  DECLARE v_period DATE;
  DECLARE v_grace, v_min_grace DATETIME(6);
  DECLARE v_held BIGINT;
  DECLARE EXIT HANDLER FOR NOT FOUND
    SIGNAL SQLSTATE '45000' SET MYSQL_ERRNO=30001, MESSAGE_TEXT='runtime pair requires individual checks';

  IF @@in_transaction = 0 THEN
    SIGNAL SQLSTATE '45000' SET MYSQL_ERRNO=30002, MESSAGE_TEXT='settlement requires transaction';
  END IF;
  IF p_reserved <= 0 OR p_actual < 0 OR p_actual > p_reserved
     OR p_outcome NOT IN ('loss','billable') OR (p_outcome='loss' AND p_actual<>0) THEN
    SIGNAL SQLSTATE '45000' SET MYSQL_ERRNO=30001, MESSAGE_TEXT='invalid settlement';
  END IF;
  scopes: LOOP
    SELECT period_start, settlement_grace_until, held_micros
      INTO v_period, v_grace, v_held
      FROM budget_lease
      WHERE tenant_id=p_tenant AND lease_id=v_lease AND line_item_id=p_item
        AND budget_scope=v_scope AND runtime_managed=TRUE AND status='active'
        AND held_micros>=p_reserved AND settlement_grace_until>p_at
      FOR UPDATE;
    SET v_min_grace=IF(v_min_grace IS NULL,v_grace,LEAST(v_min_grace,v_grace));
    UPDATE budget_lease SET held_micros=v_held-p_reserved,
      status=IF(v_held>p_reserved,'active','settled')
      WHERE tenant_id=p_tenant AND lease_id=v_lease;
    UPDATE budget_account SET leased_micros=leased_micros-p_reserved,
      spent_micros=spent_micros+p_actual, version=version+1, updated_at=NOW(6)
      WHERE tenant_id=p_tenant AND line_item_id=p_item AND budget_scope=v_scope
        AND period_start=v_period AND leased_micros>=p_reserved;
    IF ROW_COUNT()<>1 THEN
      SIGNAL SQLSTATE '45000' SET MYSQL_ERRNO=30001, MESSAGE_TEXT='runtime account requires drift check';
    END IF;
    INSERT INTO budget_reservation_settlement
      (tenant_id,reservation_id,budget_scope,period_start,lease_id,source_event_key,
       outcome,reserved_max_micros,actual_amount_micros,currency,settled_at)
      VALUES (p_tenant,p_reservation,v_scope,v_period,v_lease,p_source,
              p_outcome,p_reserved,p_actual,p_currency,p_at);
    IF v_scope='lifetime' THEN LEAVE scopes; END IF;
    SET v_scope='lifetime', v_lease=p_lifetime;
  END LOOP;
  SELECT v_min_grace;
END//
DELIMITER ;
