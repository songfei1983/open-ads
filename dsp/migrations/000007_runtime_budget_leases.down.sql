-- Drain runtime grants before running this rollback and deploying older code.
ALTER TABLE budget_account DROP CONSTRAINT chk_budget_account_risk;
ALTER TABLE budget_lease
  DROP COLUMN runtime_install_attempted,
  DROP COLUMN runtime_managed;
