-- Include both directions, signed reversals and ledger entries missing an event.
WITH entries AS (
  SELECT e.source_event_key k,BINARY l.currency AS currency,l.amount_micros payable,0 spend,1 supply,0 demand
  FROM ssp_db.publisher_payable_ledger l
  LEFT JOIN ssp_db.ssp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
  WHERE l.tenant_id=@tenant
  UNION ALL
  SELECT e.source_event_key,BINARY l.currency AS currency,0,l.amount_micros,0,1
  FROM dsp_db.advertiser_spend_ledger l
  LEFT JOIN dsp_db.dsp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
  WHERE l.tenant_id=@tenant
), events AS (
  SELECT k,currency,SUM(payable) payable,SUM(spend) spend,SUM(supply) supply,SUM(demand) demand
  FROM entries GROUP BY k,currency
)
SELECT currency,COUNT(k) event_keys,SUM(IF(k IS NULL,supply+demand,0)) orphan_entries,
       SUM(IF(k IS NOT NULL AND supply=0,1,0)) missing_payable,
       SUM(IF(k IS NOT NULL AND demand=0,1,0)) missing_spend,
       SUM(IF(k IS NOT NULL AND supply>0 AND demand>0 AND payable<>spend,1,0)) unequal_events,
       SUM(payable) payable_micros,SUM(spend) spend_micros,SUM(payable-spend) delta_micros
FROM events GROUP BY currency ORDER BY currency;
