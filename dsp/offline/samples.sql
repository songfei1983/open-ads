-- Local read-only sandbox. Caller supplies @tenant (binary), @split and @asof (UTC).
WITH exposures AS (
 SELECT DISTINCT i.source_event_key, i.tenant_id, i.placement_id, i.occurred_at,
        s.advertiser_id, s.currency, c.click_ref, c.clicked_at,
        IF(i.occurred_at < @split,'train','test') AS fold,
        IF(i.occurred_at < @split,@split,@asof) AS cutoff
 FROM dsp_db.advertiser_spend_ledger s
 JOIN dsp_db.dsp_delivery_event e ON e.tenant_id=s.tenant_id AND e.event_id=s.source_event_id
   AND e.event_type='billable' AND e.advertiser_id=s.advertiser_id
   AND e.campaign_id=s.campaign_id AND e.currency=s.currency
 JOIN ssp_db.ssp_delivery_event i ON i.tenant_id=e.tenant_id AND i.source_event_key=e.source_event_key
   AND i.event_type='impression'
 LEFT JOIN ssp_db.ssp_click c ON c.tenant_id=i.tenant_id AND c.impression_key=i.source_event_key
 WHERE s.tenant_id=@tenant AND @split < @asof AND @asof <= UTC_TIMESTAMP(6)
   AND s.recorded_at < IF(i.occurred_at < @split,@split,@asof)
   AND i.received_at < IF(i.occurred_at < @split,@split,@asof)
), labels AS (
 SELECT fold, placement_id, 'ctr' AS task, IF(clicked_at < occurred_at + INTERVAL 1 DAY,1,0) AS y
 FROM exposures WHERE occurred_at + INTERVAL 1 DAY <= cutoff
   AND (clicked_at IS NULL OR clicked_at >= occurred_at)
 UNION ALL
 SELECT fold, placement_id, 'cvr', EXISTS (
   SELECT 1 FROM dsp_db.dsp_conversion o
   WHERE o.tenant_id=x.tenant_id AND o.advertiser_id=x.advertiser_id
     AND o.currency=x.currency AND o.click_ref=x.click_ref AND o.received_at < x.cutoff
     AND o.purchased_at >= x.clicked_at AND o.purchased_at < x.clicked_at + INTERVAL 7 DAY
 )
 FROM exposures x WHERE clicked_at >= occurred_at AND clicked_at < occurred_at + INTERVAL 1 DAY
   AND clicked_at + INTERVAL 7 DAY <= cutoff
)
SELECT task, fold, LOWER(HEX(placement_id)) AS placement, COUNT(*) AS n, SUM(y) AS positives
FROM labels GROUP BY task, fold, placement_id ORDER BY task, fold, placement_id;
