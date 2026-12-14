-- One row per click. A fully refunded order still records a purchase.
WITH clicks AS (
  SELECT c.click_ref,c.clicked_at,i.occurred_at,e.advertiser_id,e.currency
  FROM ssp_db.ssp_click c
  LEFT JOIN ssp_db.ssp_delivery_event i ON i.tenant_id=c.tenant_id
    AND i.source_event_key=c.impression_key AND i.event_type='impression'
  LEFT JOIN dsp_db.dsp_delivery_event e ON e.tenant_id=c.tenant_id
    AND e.source_event_key=i.source_event_key AND e.event_type='billable'
  WHERE c.tenant_id=@tenant AND c.clicked_at<=@now
), eligible AS (
  SELECT *, IFNULL(clicked_at>=occurred_at AND clicked_at<occurred_at+INTERVAL 1 DAY
       AND advertiser_id IS NOT NULL AND clicked_at+INTERVAL 7 DAY<=@now,0) AS mature
  FROM clicks
)
SELECT COUNT(*) clicks, COUNT(IF(occurred_at IS NULL,1,NULL)) missing_impression,
       COUNT(IF(occurred_at IS NOT NULL AND advertiser_id IS NULL,1,NULL)) missing_billable,
       COUNT(IF(mature,1,NULL)) mature_clicks,
       COUNT(IF(mature AND EXISTS (
         SELECT 1 FROM dsp_db.dsp_conversion o WHERE o.tenant_id=@tenant
           AND o.advertiser_id=x.advertiser_id AND BINARY o.currency=BINARY x.currency AND o.click_ref=x.click_ref
           AND o.purchased_at>=x.clicked_at AND o.purchased_at<x.clicked_at+INTERVAL 7 DAY
           AND o.received_at<@now
       ),1,NULL)) converted
FROM eligible x;
