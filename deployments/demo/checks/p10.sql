SELECT status, count() AS definitions, uniqExact(provider_id) AS providers
FROM (
  SELECT provider_id, segment_id, argMax(status, tuple(version, written_at, status)) AS status
  FROM dmp.dmp_segment_definition_version
  WHERE tenant_id=toUUID('{tenant}') AND valid_from<=now64(3) AND written_at<=now64(3)
  GROUP BY provider_id, segment_id
)
GROUP BY status ORDER BY status FORMAT JSONEachRow
