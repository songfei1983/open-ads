-- Candidate PostgreSQL single-statement claim. All timestamps are UTC.
PREPARE claim(bytea, timestamp, integer, interval) AS
WITH due AS (
  SELECT tenant_id, event_id FROM ssp_billable_outbox
  WHERE tenant_id=$1 AND published_at IS NULL
    AND status IN ('pending','sending') AND next_attempt_at <= $2
  ORDER BY next_attempt_at,event_id
  LIMIT $3 FOR UPDATE SKIP LOCKED
)
UPDATE ssp_billable_outbox AS o
SET status='sending', attempt_count=o.attempt_count+1, next_attempt_at=$2+$4
FROM due
WHERE (o.tenant_id,o.event_id)=(due.tenant_id,due.event_id)
RETURNING encode(o.event_id,'hex'),o.attempt_count;
