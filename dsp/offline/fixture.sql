SET @tenant=1, @split=TIMESTAMP('2025-02-01'), @asof=TIMESTAMP('2025-03-01');
WITH events AS (
 SELECT 1 id, TIMESTAMP('2025-01-01') t UNION ALL
 SELECT 2, TIMESTAMP('2025-01-02') UNION ALL
 SELECT 3, TIMESTAMP('2025-01-03') UNION ALL
 SELECT 4, TIMESTAMP('2025-01-28') UNION ALL
 SELECT 5, TIMESTAMP('2025-01-31 12:00') UNION ALL
 SELECT 6, TIMESTAMP('2025-02-02') UNION ALL
 SELECT 7, TIMESTAMP('2025-02-03') UNION ALL
 SELECT 8, TIMESTAMP('2025-02-28 12:00')
), advertiser_spend_ledger AS (
 SELECT 1 tenant_id, id source_event_id, 1 advertiser_id, 1 campaign_id, 'USD' currency, t recorded_at FROM events
), dsp_delivery_event AS (
 SELECT *, source_event_id event_id, source_event_id source_event_key, 'billable' event_type FROM advertiser_spend_ledger
), ssp_delivery_event AS (
 SELECT 1 tenant_id, id source_event_key, UNHEX(REPEAT('01',16)) placement_id,
        t occurred_at, t received_at, 'impression' event_type FROM events
), ssp_click AS (
 SELECT 1 tenant_id, id impression_key, id click_ref,
        IF(id=7,t+INTERVAL 1 DAY,t) clicked_at FROM events WHERE id<>3
), dsp_conversion AS (
 SELECT 1 tenant_id, 1 advertiser_id, 'USD' currency, 1 click_ref, TIMESTAMP('2025-01-02') purchased_at,
        TIMESTAMP('2025-01-03') received_at UNION ALL
 SELECT 1,1,'USD',1,'2025-01-03','2025-01-04' UNION ALL
 SELECT 1,1,'USD',2,'2025-01-03','2025-02-02' UNION ALL
 SELECT 2,1,'USD',2,'2025-01-03','2025-01-04' UNION ALL
 SELECT 1,1,'USD',6,'2025-02-09','2025-02-10'
),
