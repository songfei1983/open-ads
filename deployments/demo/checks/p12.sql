SELECT s.status ssp_status,d.status dsp_status,s.default_currency ssp_currency,
       d.default_currency dsp_currency,
       IF(s.tenant_id IS NOT NULL AND d.tenant_id IS NOT NULL AND BINARY s.status=BINARY d.status
          AND (BINARY s.default_currency <=> BINARY d.default_currency),1,0) consistent
FROM (SELECT @tenant AS tenant_id) t
LEFT JOIN ssp_db.tenant s ON s.tenant_id=t.tenant_id
LEFT JOIN dsp_db.tenant d ON d.tenant_id=t.tenant_id;
