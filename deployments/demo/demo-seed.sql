-- Open Ads · demo  |  Only for clean local databases after migrations.
-- Run with python3 deployments/demo/seed.py to install PNGs, publish and verify.
-- Names use demo. Binary IDs, domains, checksums and currencies retain protocol formats.
SET NAMES utf8mb4;
START TRANSACTION;
USE dsp_db;
-- VAST 4.2 直出视频素材，通过 DSP 管理 API 获取 XML。
INSERT INTO `dsp_vast_creative` (`tenant_id`,`creative_id`,`title`,`media_url`,`impression_url`,`click_url`,`width_px`,`height_px`,`duration_seconds`,`line_item_id`)
VALUES (0x00000000000000000000000000000001,'01a26f9b7bde00000000000000000006','demo VAST 视频','http://127.0.0.1:8083/ui/assets/demo-instream.mp4','https://example.com/demo/impression','https://example.com/demo/video',640,360,6,'01a26f9b7bc47e529d0ac9548019fecf');

-- 广告主 → 活动 → 投放单元 → 定向与素材。两种尺寸各出价 4.20 USD CPM。

INSERT INTO `advertiser` (`tenant_id`, `advertiser_id`, `status`, `default_currency`, `version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7B9A7BC188521539C14FCBFB,'active','USD',1,UTC_TIMESTAMP(6));

INSERT INTO `campaign` (`tenant_id`, `campaign_id`, `advertiser_id`, `status`, `starts_at`, `ends_at`, `version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BA07945862C707BC98E65FC,0x01A26F9B7B9A7BC188521539C14FCBFB,'active','2025-01-01 00:00:00.000000',NULL,1,UTC_TIMESTAMP(6));

INSERT INTO `creative` (`tenant_id`, `creative_id`, `status`, `format`, `asset_ref`, `asset_sha256`, `asset_width_px`, `asset_height_px`, `landing_url`, `version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BC17748ABD49B18A57ED2DC,'active','image/png','as:00000000000000000000000000000001:11bce48b5d5980ce90f1a8fc745133ca57393d217684f0a5fc08e375fb1f2076',0x11BCE48B5D5980CE90F1A8FC745133CA57393D217684F0A5FC08E375FB1F2076,728,90,'https://example.com/demo/728',1,UTC_TIMESTAMP(6));

INSERT INTO `creative` (`tenant_id`, `creative_id`, `status`, `format`, `asset_ref`, `asset_sha256`, `asset_width_px`, `asset_height_px`, `landing_url`, `version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD1712E961DD2B4C319F55B,'active','image/png','as:00000000000000000000000000000001:e54432048cd6f0e229f2c60e9d2f630492628122402d97342a2201f114969251',0xE54432048CD6F0E229F2C60E9D2F630492628122402D97342A2201F114969251,300,250,'https://example.com/demo/300',1,UTC_TIMESTAMP(6));

INSERT INTO `line_item` (`tenant_id`, `line_item_id`, `campaign_id`, `status`, `starts_at`, `ends_at`, `currency`, `bid_cpm_micros`, `daily_budget_micros`, `lifetime_budget_micros`, `targeting_version`, `version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BC47E529D0AC9548019FECF,0x01A26F9B7BA07945862C707BC98E65FC,'active',NULL,NULL,'USD',4200000,100000000,1000000000,1,1,UTC_TIMESTAMP(6));

INSERT INTO `line_item` (`tenant_id`, `line_item_id`, `campaign_id`, `status`, `starts_at`, `ends_at`, `currency`, `bid_cpm_micros`, `daily_budget_micros`, `lifetime_budget_micros`, `targeting_version`, `version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD37742895D91200949D49A,0x01A26F9B7BA07945862C707BC98E65FC,'active',NULL,NULL,'USD',4200000,100000000,1000000000,1,1,UTC_TIMESTAMP(6));

INSERT INTO `line_item_targeting_version` (`tenant_id`, `line_item_id`, `targeting_version`, `targeting_spec`, `created_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BC47E529D0AC9548019FECF,1,'{"site_domains":["publisher.test"],"banner_sizes":[{"w":728,"h":90}]}',UTC_TIMESTAMP(6));

INSERT INTO `line_item_targeting_version` (`tenant_id`, `line_item_id`, `targeting_version`, `targeting_spec`, `created_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD37742895D91200949D49A,1,'{"site_domains":["publisher.test"],"banner_sizes":[{"w":300,"h":250}]}',UTC_TIMESTAMP(6));

INSERT INTO `line_item_creative` (`tenant_id`, `line_item_id`, `creative_id`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BC47E529D0AC9548019FECF,0x01A26F9B7BC17748ABD49B18A57ED2DC);

INSERT INTO `line_item_creative` (`tenant_id`, `line_item_id`, `creative_id`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD37742895D91200949D49A,0x01A26F9B7BD1712E961DD2B4C319F55B);

-- 独立的演示隔离记录：迟到通知已拒绝，不影响预算和账本。
INSERT INTO dsp_notice_quarantine
(tenant_id, quarantine_id, reservation_id, source_event_key, outcome, reason_code,
 payload_hash, status, received_at, resolved_at, resolved_by, resolution_reason)
VALUES (0x00000000000000000000000000000001, 0xde000000000070008000000000000001,
 0xde000000000070008000000000000002, UNHEX(SHA2('demo-late', 256)), 'billable',
 'grace_expired', UNHEX(SHA2('demo-notice', 256)), 'rejected',
 UTC_TIMESTAMP(6) - INTERVAL 1 HOUR, UTC_TIMESTAMP(6),
 0xde000000000070008000000000000003, 'demo 迟到通知已超过宽限期，拒绝入账');

USE ssp_db;
-- 媒体 → 网站 → 广告位。01/02 成交，03 高底价，04 无匹配尺寸，05 保留草稿。

INSERT INTO `publisher` (`tenant_id`, `publisher_id`, `name`, `status`, `version`, `published_version`, `created_at`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD670AB9F812963B34AEEA9,'demo Open Ads','draft',1,0,UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));

INSERT INTO `property` (`tenant_id`, `property_id`, `publisher_id`, `name`, `property_type`, `external_id`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD670AB9F812963B34AEEA9,'demo Publisher','site','publisher.test','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `auction_policy` (`tenant_id`, `auction_policy_id`, `name`, `auction_type`, `tie_breaker`, `floor_enforcement`, `currency_policy`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BD97738A07546823C77BF87,'demo First price',1,'dsp_priority_then_ssp_hash','strict','exact_match','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDA7C9A81262B509135843C,'demo 01 横幅 · 成交',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'banner',728,90,1000000,'USD','no_identity','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDC78C596177EDBDE02D7D8,'demo 02 矩形 · 成交',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'banner',300,250,1000000,'USD','no_identity','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDD7773BA19BE25D7626AFE,'demo 03 底价过高 · 无填充',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'banner',728,90,9000000,'USD','no_identity','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDE79BFAA37003970B4BE1F,'demo 04 尺寸无匹配 · 无填充',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'banner',320,50,1000000,'USD','no_identity','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDF76029D41F8072212F4AF,'demo 05 草稿 · 未发布',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'banner',728,90,1000000,'USD','no_identity','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

-- 发布由 seed.py 通过 SSP API 完成。
INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDE00000000000000000006,'demo 06 视频 · VAST',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'video',640,360,1000000,'USD','no_identity','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `placement` (`tenant_id`, `placement_id`, `name`, `property_id`, `auction_policy_id`, `media_type`, `width_px`, `height_px`, `floor_cpm_micros`, `currency`, `privacy_policy`, `allowed_origins`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BDE00000000000000000007,'demo 07 受众解析 · DMP',0x01A26F9B7BD875E889C75A17C5AC1D16,0x01A26F9B7BD97738A07546823C77BF87,'banner',728,90,1000000,'USD','consent_required','["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]','draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `supply_endpoint` (`tenant_id`, `endpoint_id`, `name`, `property_id`, `protocol_version`, `credential_sha256`, `allowed_origins`, `rate_limit_per_second`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BE07ED4A0B182632F2D6540,'demo Supply',0x01A26F9B7BD875E889C75A17C5AC1D16,'openrtb2.6',0xDDFC04B14881C127F966287BF57D7CF9922A2B93928060D20C5C2679014DDB88,'["http://127.0.0.1:8083","http://localhost:8083","https://publisher.test"]',100,'draft',1,0,UTC_TIMESTAMP(6));

INSERT INTO `dsp_endpoint` (`tenant_id`, `dsp_endpoint_id`, `name`, `bid_url`, `openrtb_profile`, `callback_host_allowlist`, `priority`, `timeout_ms`, `status`, `version`, `published_version`, `updated_at`)
VALUES (0x00000000000000000000000000000001,0x01A26F9B7BE174158879F9B4A52F4102,'demo DSP','http://dsp:8081/openrtb2/bid','openrtb2.6','["dsp"]',10,50,'draft',1,0,UTC_TIMESTAMP(6));
COMMIT;
