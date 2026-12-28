-- Shortening the TTL may immediately remove live replay records.
-- Only run after the seven-day replay commitments have been honored.
ALTER TABLE dmp.dmp_idempotency
  MODIFY TTL toDateTime(recorded_at) + INTERVAL 24 HOUR
  SETTINGS materialize_ttl_after_modify = 1, mutations_sync = 1;
