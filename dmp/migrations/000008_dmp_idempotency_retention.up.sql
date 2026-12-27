-- The TTL clock has whole-second precision. Round the expiration up so even a
-- result recorded at .999 survives for at least seven full days.
ALTER TABLE dmp.dmp_idempotency
  MODIFY TTL toDateTime(recorded_at) + INTERVAL 604801 SECOND
  SETTINGS materialize_ttl_after_modify = 1, mutations_sync = 1;
