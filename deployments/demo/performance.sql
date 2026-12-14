-- Local, offline, read-only. Never grant the serving identities cross-database access.
-- One row per tenant, advertiser, campaign and currency. All dates in UTC.
WITH spend AS (
  SELECT tenant_id, source_event_id, advertiser_id, campaign_id, currency,
         SUM(amount_micros) AS cost
    FROM dsp_db.advertiser_spend_ledger
   GROUP BY tenant_id, source_event_id, advertiser_id, campaign_id, currency
), orders AS (
  SELECT tenant_id, advertiser_id, order_key, MAX(event_version) AS event_version
    FROM dsp_db.dsp_conversion
   GROUP BY tenant_id, advertiser_id, order_key
), attributed AS (
  SELECT o.tenant_id, o.advertiser_id, o.currency, c.impression_key,
         COUNT(*) AS purchases, SUM(o.gross_micros - o.refunded_micros) AS revenue
    FROM dsp_db.dsp_conversion o
    JOIN orders USING (tenant_id, advertiser_id, order_key, event_version)
    JOIN ssp_db.ssp_click c ON c.tenant_id=o.tenant_id AND c.click_ref=o.click_ref
   WHERE o.purchased_at >= c.clicked_at AND o.purchased_at < c.clicked_at + INTERVAL 7 DAY
   GROUP BY o.tenant_id, o.advertiser_id, o.currency, c.impression_key
), totals AS (
  SELECT s.tenant_id, s.advertiser_id, s.campaign_id, s.currency,
         IF(@daily,DATE(i.occurred_at),NULL) AS impression_day,
         COUNT(*) AS impressions, COUNT(c.click_ref) AS clicks,
         COUNT(CASE WHEN c.clicked_at + INTERVAL 7 DAY <= UTC_TIMESTAMP(6) THEN 1 END) AS mature,
         COUNT(CASE WHEN c.clicked_at + INTERVAL 7 DAY <= UTC_TIMESTAMP(6) THEN a.purchases END) AS converted,
         SUM(s.cost) AS cost, COALESCE(SUM(a.revenue),0) AS revenue,
         COALESCE(SUM(a.purchases),0) AS purchases
    FROM spend s
    JOIN dsp_db.dsp_delivery_event e ON e.tenant_id=s.tenant_id AND e.event_id=s.source_event_id
       AND e.event_type='billable' AND e.advertiser_id=s.advertiser_id AND e.campaign_id=s.campaign_id
       AND e.currency=s.currency
    JOIN ssp_db.ssp_delivery_event i ON i.tenant_id=e.tenant_id AND i.source_event_key=e.source_event_key
       AND i.event_type='impression'
    LEFT JOIN ssp_db.ssp_click c ON c.tenant_id=i.tenant_id AND c.impression_key=i.source_event_key
    LEFT JOIN attributed a ON a.tenant_id=s.tenant_id AND a.advertiser_id=s.advertiser_id
       AND a.currency=s.currency AND a.impression_key=c.impression_key
   GROUP BY s.tenant_id, s.advertiser_id, s.campaign_id, s.currency, impression_day
)
SELECT LOWER(HEX(tenant_id)) AS tenant, LOWER(HEX(advertiser_id)) AS advertiser,
       LOWER(HEX(campaign_id)) AS campaign, currency, impressions, clicks, mature, purchases,
       cost AS spend_micros, revenue AS net_revenue_micros,
       clicks * 1.000000 / impressions AS ctr,
       converted * 1.000000 / NULLIF(mature,0) AS cvr,
       cost / (1000.000000 * impressions) AS ecpm,
       cost / (1000000.000000 * NULLIF(clicks,0)) AS cpc,
       cost / (1000000.000000 * NULLIF(purchases,0)) AS cpa,
       IF(cost > 0, revenue * 1.000000 / cost, NULL) AS roas,
       converted, impression_day
  FROM totals ORDER BY tenant, advertiser, campaign, currency;
