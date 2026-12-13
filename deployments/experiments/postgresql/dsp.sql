-- PG-02 isolated empty-database migration. Use a separate database for each service.

BEGIN;

-- 000001_init_dsp_schema.up.sql

CREATE TABLE tenant (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  display_name VARCHAR(128) NOT NULL,
  status VARCHAR(16) NOT NULL,
  default_currency CHAR(3) NULL,
  created_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  PRIMARY KEY (tenant_id)
);

CREATE TABLE dsp_config_outbox (
  event_id BYTEA CHECK (octet_length(event_id) = 16) NOT NULL,
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  aggregate_type VARCHAR(32) NOT NULL,
  aggregate_id BYTEA CHECK (octet_length(aggregate_id) = 16) NOT NULL,
  aggregate_version NUMERIC(20,0) CHECK (aggregate_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  created_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  published_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  failed_attempts INTEGER CHECK (failed_attempts BETWEEN 0 AND 65535) NOT NULL DEFAULT 0,
  last_failed_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  last_error_sanitized VARCHAR(512) NULL,
  PRIMARY KEY (event_id)
);

CREATE INDEX idx_dsp_outbox_pending ON dsp_config_outbox (published_at, created_at);

CREATE TABLE advertiser (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  advertiser_id BYTEA CHECK (octet_length(advertiser_id) = 16) NOT NULL,
  status VARCHAR(16) NOT NULL,
  default_currency CHAR(3) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, advertiser_id),
  CONSTRAINT fk_advertiser_tenant FOREIGN KEY (tenant_id)
    REFERENCES tenant (tenant_id)
);

CREATE TABLE campaign (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  campaign_id BYTEA CHECK (octet_length(campaign_id) = 16) NOT NULL,
  advertiser_id BYTEA CHECK (octet_length(advertiser_id) = 16) NOT NULL,
  status VARCHAR(16) NOT NULL,
  starts_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  ends_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, campaign_id),

  CONSTRAINT fk_campaign_advertiser FOREIGN KEY (tenant_id, advertiser_id)
    REFERENCES advertiser (tenant_id, advertiser_id)
);

CREATE INDEX idx_campaign_advertiser ON campaign (tenant_id, advertiser_id, status);

CREATE TABLE line_item (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  campaign_id BYTEA CHECK (octet_length(campaign_id) = 16) NOT NULL,
  status VARCHAR(16) NOT NULL,
  starts_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  ends_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  currency CHAR(3) NOT NULL,
  bid_cpm_micros BIGINT NOT NULL CHECK (bid_cpm_micros >= 0),
  daily_budget_micros BIGINT NOT NULL CHECK (daily_budget_micros >= 0),
  lifetime_budget_micros BIGINT NOT NULL CHECK (lifetime_budget_micros >= 0),
  targeting_version NUMERIC(20,0) CHECK (targeting_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, line_item_id),

  CONSTRAINT fk_line_campaign FOREIGN KEY (tenant_id, campaign_id)
    REFERENCES campaign (tenant_id, campaign_id)
);

CREATE INDEX idx_line_campaign ON line_item (tenant_id, campaign_id, status);

CREATE TABLE line_item_targeting_version (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  targeting_version NUMERIC(20,0) CHECK (targeting_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  targeting_spec JSON NOT NULL,
  created_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, line_item_id, targeting_version),
  CONSTRAINT fk_targeting_line FOREIGN KEY (tenant_id, line_item_id)
    REFERENCES line_item (tenant_id, line_item_id)
);

CREATE TABLE creative (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  creative_id BYTEA CHECK (octet_length(creative_id) = 16) NOT NULL,
  status VARCHAR(16) NOT NULL,
  format VARCHAR(24) NOT NULL,
  asset_ref VARCHAR(128) NOT NULL,
  asset_sha256 BYTEA CHECK (octet_length(asset_sha256) = 32) NOT NULL,
  asset_width_px INTEGER CHECK (asset_width_px BETWEEN 0 AND 65535) NOT NULL,
  asset_height_px INTEGER CHECK (asset_height_px BETWEEN 0 AND 65535) NOT NULL,
  landing_url VARCHAR(2048) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, creative_id)
);

CREATE INDEX idx_creative_format ON creative (tenant_id, format, status);

CREATE TABLE line_item_creative (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  creative_id BYTEA CHECK (octet_length(creative_id) = 16) NOT NULL,
  PRIMARY KEY (tenant_id, line_item_id, creative_id),
  CONSTRAINT fk_lic_line FOREIGN KEY (tenant_id, line_item_id)
    REFERENCES line_item (tenant_id, line_item_id),
  CONSTRAINT fk_lic_creative FOREIGN KEY (tenant_id, creative_id)
    REFERENCES creative (tenant_id, creative_id)
);

CREATE TABLE budget_account (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  budget_scope VARCHAR(16) NOT NULL,
  period_start DATE NOT NULL,
  currency CHAR(3) NOT NULL,
  budget_limit_micros BIGINT NOT NULL CHECK (budget_limit_micros >= 0),
  spent_micros BIGINT NOT NULL CHECK (spent_micros >= 0),
  leased_micros BIGINT NOT NULL CHECK (leased_micros >= 0),
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, line_item_id, budget_scope, period_start),
  CONSTRAINT fk_budget_line FOREIGN KEY (tenant_id, line_item_id)
    REFERENCES line_item (tenant_id, line_item_id)
);

CREATE TABLE budget_lease (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  lease_id BYTEA CHECK (octet_length(lease_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  budget_scope VARCHAR(16) NOT NULL,
  period_start DATE NOT NULL,
  owner_instance VARCHAR(128) NOT NULL,
  amount_micros BIGINT NOT NULL CHECK (amount_micros >= 0),
  held_micros BIGINT NOT NULL CHECK (held_micros >= 0),
  settlement_grace_until TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  status VARCHAR(16) NOT NULL,
  expires_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, lease_id)
);

CREATE INDEX idx_lease_expiry ON budget_lease (status, expires_at, settlement_grace_until);

CREATE INDEX idx_lease_owner ON budget_lease (tenant_id, owner_instance, line_item_id);

CREATE TABLE budget_reservation_settlement (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  reservation_id BYTEA CHECK (octet_length(reservation_id) = 16) NOT NULL,
  budget_scope VARCHAR(16) NOT NULL,
  period_start DATE NOT NULL,
  lease_id BYTEA CHECK (octet_length(lease_id) = 16) NOT NULL,
  source_event_key BYTEA CHECK (octet_length(source_event_key) = 32) NOT NULL,
  outcome VARCHAR(16) NOT NULL,
  reserved_max_micros BIGINT NOT NULL CHECK (reserved_max_micros >= 0),
  actual_amount_micros BIGINT NOT NULL CHECK (actual_amount_micros >= 0),
  currency CHAR(3) NOT NULL,
  settled_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, reservation_id, budget_scope, period_start),
  CONSTRAINT uq_reservation_source_event UNIQUE (tenant_id, source_event_key, budget_scope, period_start),
  CONSTRAINT fk_reservation_lease FOREIGN KEY (tenant_id, lease_id)
    REFERENCES budget_lease (tenant_id, lease_id)
);

CREATE TABLE dsp_notice_quarantine (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  quarantine_id BYTEA CHECK (octet_length(quarantine_id) = 16) NOT NULL,
  reservation_id BYTEA CHECK (octet_length(reservation_id) = 16) NOT NULL,
  source_event_key BYTEA CHECK (octet_length(source_event_key) = 32) NOT NULL,
  outcome VARCHAR(16) NOT NULL,
  reason_code VARCHAR(48) NOT NULL,
  payload_hash BYTEA CHECK (octet_length(payload_hash) = 32) NOT NULL,
  status VARCHAR(16) NOT NULL,
  received_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  resolved_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  resolved_by BYTEA CHECK (octet_length(resolved_by) = 16) NULL,
  resolution_reason VARCHAR(512) NULL,
  PRIMARY KEY (tenant_id, quarantine_id),
  CONSTRAINT uq_dsp_quarantine_event UNIQUE (tenant_id, source_event_key)
);

CREATE INDEX idx_dsp_quarantine_status ON dsp_notice_quarantine (tenant_id, status, received_at);

CREATE TABLE dsp_delivery_event (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  event_id BYTEA CHECK (octet_length(event_id) = 16) NOT NULL,
  source_event_key BYTEA CHECK (octet_length(source_event_key) = 32) NOT NULL,
  event_type VARCHAR(24) NOT NULL,
  auction_id VARCHAR(128) NOT NULL,
  bid_id VARCHAR(128) NOT NULL,
  imp_id VARCHAR(128) NOT NULL,
  advertiser_id BYTEA CHECK (octet_length(advertiser_id) = 16) NOT NULL,
  campaign_id BYTEA CHECK (octet_length(campaign_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  creative_id BYTEA CHECK (octet_length(creative_id) = 16) NULL,
  currency CHAR(3) NOT NULL,
  amount_micros BIGINT NULL CHECK (amount_micros IS NULL OR amount_micros >= 0),
  occurred_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  received_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  schema_version INTEGER CHECK (schema_version BETWEEN 0 AND 65535) NOT NULL,
  PRIMARY KEY (tenant_id, event_id),
  CONSTRAINT uq_dsp_event_source UNIQUE (tenant_id, source_event_key)
);

CREATE INDEX idx_dsp_event_auction ON dsp_delivery_event (tenant_id, auction_id, imp_id, occurred_at);

CREATE INDEX idx_dsp_event_line_time ON dsp_delivery_event (tenant_id, line_item_id, occurred_at);

CREATE TABLE advertiser_spend_ledger (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  entry_id BYTEA CHECK (octet_length(entry_id) = 16) NOT NULL,
  idempotency_key BYTEA CHECK (octet_length(idempotency_key) = 32) NOT NULL,
  source_event_id BYTEA CHECK (octet_length(source_event_id) = 16) NOT NULL,
  advertiser_id BYTEA CHECK (octet_length(advertiser_id) = 16) NOT NULL,
  campaign_id BYTEA CHECK (octet_length(campaign_id) = 16) NOT NULL,
  line_item_id BYTEA CHECK (octet_length(line_item_id) = 16) NOT NULL,
  entry_type VARCHAR(16) NOT NULL,
  amount_micros BIGINT NOT NULL CHECK (amount_micros <> 0),
  reverses_entry_id BYTEA CHECK (octet_length(reverses_entry_id) = 16) NULL,
  currency CHAR(3) NOT NULL,
  occurred_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  recorded_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, entry_id),
  CONSTRAINT uq_spend_ledger_idempotency UNIQUE (tenant_id, idempotency_key)
);

CREATE INDEX idx_spend_advertiser_time ON advertiser_spend_ledger (tenant_id, advertiser_id, occurred_at);

-- 000002_add_dsp_creative_asset_registry.up.sql

CREATE TABLE dsp_creative_asset_registry (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  asset_ref VARCHAR(128) NOT NULL,
  asset_sha256 BYTEA CHECK (octet_length(asset_sha256) = 32) NOT NULL,
  content_size_bytes NUMERIC(20,0) CHECK (content_size_bytes BETWEEN 0 AND 18446744073709551615) NOT NULL,
  width_px INTEGER CHECK (width_px BETWEEN 0 AND 65535) NOT NULL,
  height_px INTEGER CHECK (height_px BETWEEN 0 AND 65535) NOT NULL,
  mime_type VARCHAR(32) NOT NULL,
  uploaded_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, asset_ref)
);

-- 000003_add_dsp_published_config.up.sql

CREATE TABLE dsp_config_manifest_clock (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  manifest_version NUMERIC(20,0) CHECK (manifest_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  PRIMARY KEY (tenant_id)
);

CREATE TABLE dsp_published_config (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  aggregate_type VARCHAR(32) NOT NULL,
  aggregate_id BYTEA CHECK (octet_length(aggregate_id) = 16) NOT NULL,
  aggregate_version NUMERIC(20,0) CHECK (aggregate_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  config_version NUMERIC(20,0) CHECK (config_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  payload JSON NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, aggregate_type, aggregate_id)
);

CREATE INDEX idx_dsp_published_config_version ON dsp_published_config (tenant_id, config_version);

ALTER TABLE dsp_config_outbox
  ADD COLUMN next_attempt_at TIMESTAMP(6) WITHOUT TIME ZONE NULL;

CREATE INDEX idx_dsp_outbox_retry ON dsp_config_outbox (tenant_id, published_at, next_attempt_at, created_at);

-- 000004_dsp_quarantine_resolution.up.sql

ALTER TABLE dsp_notice_quarantine ADD CONSTRAINT chk_dsp_quarantine_status
  CHECK (status IN ('pending', 'accepted', 'rejected', 'resolved'));

-- 000005_dsp_spend_ledger_constraints.up.sql

ALTER TABLE advertiser_spend_ledger
  ADD CONSTRAINT chk_advertiser_spend_type CHECK (entry_type IN ('billable', 'reversal', 'adjustment')),
  ADD CONSTRAINT chk_advertiser_spend_reversal CHECK ((entry_type = 'reversal') = (reverses_entry_id IS NOT NULL)),

  ADD CONSTRAINT fk_advertiser_spend_reversal FOREIGN KEY (tenant_id, reverses_entry_id)
    REFERENCES advertiser_spend_ledger (tenant_id, entry_id);

CREATE INDEX idx_advertiser_spend_reversal ON advertiser_spend_ledger (tenant_id, reverses_entry_id);

-- 000006_dsp_spend_audit.up.sql

CREATE TABLE advertiser_spend_audit (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  audit_id BYTEA CHECK (octet_length(audit_id) = 16) NOT NULL,
  entry_id BYTEA CHECK (octet_length(entry_id) = 16) NOT NULL,
  reverses_entry_id BYTEA CHECK (octet_length(reverses_entry_id) = 16) NULL,
  action VARCHAR(24) NOT NULL,
  amount_micros BIGINT NOT NULL,
  reason VARCHAR(512) NOT NULL,
  actor VARCHAR(64) NOT NULL,
  request_id VARCHAR(64) NULL,
  recorded_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, audit_id),

  CONSTRAINT chk_spend_audit_action CHECK (action IN ('reversal')),
  CONSTRAINT fk_spend_audit_entry FOREIGN KEY (tenant_id, entry_id)
    REFERENCES advertiser_spend_ledger (tenant_id, entry_id)
);

CREATE INDEX idx_spend_audit_entry ON advertiser_spend_audit (tenant_id, entry_id, recorded_at);

-- 000007_runtime_budget_leases.up.sql

ALTER TABLE budget_account
  ADD CONSTRAINT chk_budget_account_risk CHECK
    (spent_micros <= budget_limit_micros AND leased_micros <= budget_limit_micros - spent_micros);

ALTER TABLE budget_lease
  ADD COLUMN runtime_managed BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN runtime_install_attempted BOOLEAN NOT NULL DEFAULT FALSE;

COMMIT;
