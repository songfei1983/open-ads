ALTER TABLE budget_account
  ADD CONSTRAINT chk_budget_account_risk CHECK
    (spent_micros <= budget_limit_micros AND leased_micros <= budget_limit_micros - spent_micros);

-- Runtime grants keep all unprocessed risk in held_micros until settlement
-- or grace-period reclamation. Historical leases retain their original rules.
ALTER TABLE budget_lease
  ADD COLUMN runtime_managed BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN runtime_install_attempted BOOLEAN NOT NULL DEFAULT FALSE;
