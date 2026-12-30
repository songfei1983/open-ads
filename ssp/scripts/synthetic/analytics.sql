CREATE TABLE synthetic_raw (tenant String,source String,event_id String,payload String) ENGINE=MergeTree ORDER BY (tenant,source,event_id);
CREATE VIEW synthetic_events AS SELECT tenant,source,event_id,any(payload) AS payload
 FROM synthetic_raw AS r GROUP BY tenant,source,event_id HAVING uniqExact(r.payload)=1;
