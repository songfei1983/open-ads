-- UTC daily accounts. Hourly reference is informational for unpaced lines.
SELECT currency, COUNT(*) accounts, SUM(budget_limit_micros) limit_micros,
       SUM(spent_micros) spent_micros, SUM(leased_micros) held_micros,
       SUM(spent_micros > budget_limit_micros - leased_micros) over_limit,
       SUM(spent_micros > FLOOR(CAST(budget_limit_micros AS DECIMAL(24,0)) * (HOUR(@now)+1) / 24)) ahead_of_linear
FROM dsp_db.budget_account
WHERE tenant_id=@tenant AND budget_scope='daily' AND period_start=DATE(@now)
GROUP BY currency ORDER BY currency;
