SELECT c.status, COUNT(*) creatives, SUM(a.asset_ref IS NULL) unregistered,
       SUM(IF(a.asset_ref IS NULL,0,c.asset_sha256<>a.asset_sha256
         OR c.asset_width_px<>a.width_px OR c.asset_height_px<>a.height_px)) metadata_mismatch
FROM dsp_db.creative c LEFT JOIN dsp_db.dsp_creative_asset_registry a
 ON a.tenant_id=c.tenant_id AND a.asset_ref=c.asset_ref
WHERE c.tenant_id=@tenant GROUP BY c.status ORDER BY c.status;
