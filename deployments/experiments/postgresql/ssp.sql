-- PG-02 isolated empty-database migration. Use a separate database for each service.

BEGIN;

-- 000001_init_ssp_schema.up.sql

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

CREATE TABLE publisher (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  publisher_id BYTEA CHECK (octet_length(publisher_id) = 16) NOT NULL,
  status VARCHAR(16) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  created_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, publisher_id),
  CONSTRAINT fk_publisher_tenant FOREIGN KEY (tenant_id)
    REFERENCES tenant (tenant_id)
);

CREATE TABLE property (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  property_id BYTEA CHECK (octet_length(property_id) = 16) NOT NULL,
  publisher_id BYTEA CHECK (octet_length(publisher_id) = 16) NOT NULL,
  property_type VARCHAR(16) NOT NULL,
  external_id VARCHAR(128) NOT NULL,
  status VARCHAR(16) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, property_id),
  CONSTRAINT uq_property_external UNIQUE (tenant_id, property_type, external_id),

  CONSTRAINT fk_property_publisher FOREIGN KEY (tenant_id, publisher_id)
    REFERENCES publisher (tenant_id, publisher_id)
);

CREATE INDEX idx_property_publisher ON property (tenant_id, publisher_id, status);

CREATE TABLE auction_policy (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  auction_policy_id BYTEA CHECK (octet_length(auction_policy_id) = 16) NOT NULL,
  auction_type SMALLINT CHECK (auction_type BETWEEN 0 AND 255) NOT NULL,
  tie_breaker VARCHAR(32) NOT NULL,
  floor_enforcement VARCHAR(16) NOT NULL,
  currency_policy VARCHAR(24) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, auction_policy_id)
);

CREATE TABLE placement (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  placement_id BYTEA CHECK (octet_length(placement_id) = 16) NOT NULL,
  property_id BYTEA CHECK (octet_length(property_id) = 16) NOT NULL,
  auction_policy_id BYTEA CHECK (octet_length(auction_policy_id) = 16) NOT NULL,
  media_type VARCHAR(24) NOT NULL,
  floor_cpm_micros BIGINT NOT NULL CHECK (floor_cpm_micros >= 0),
  currency CHAR(3) NOT NULL,
  privacy_policy VARCHAR(24) NOT NULL,
  status VARCHAR(16) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, placement_id),

  CONSTRAINT fk_placement_property FOREIGN KEY (tenant_id, property_id)
    REFERENCES property (tenant_id, property_id),
  CONSTRAINT fk_placement_auction_policy FOREIGN KEY (tenant_id, auction_policy_id)
    REFERENCES auction_policy (tenant_id, auction_policy_id)
);

CREATE INDEX idx_placement_property ON placement (tenant_id, property_id, status);

CREATE TABLE supply_endpoint (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  endpoint_id BYTEA CHECK (octet_length(endpoint_id) = 16) NOT NULL,
  property_id BYTEA CHECK (octet_length(property_id) = 16) NOT NULL,
  protocol_version VARCHAR(16) NOT NULL,
  status VARCHAR(16) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  PRIMARY KEY (tenant_id, endpoint_id),

  CONSTRAINT fk_endpoint_property FOREIGN KEY (tenant_id, property_id)
    REFERENCES property (tenant_id, property_id)
);

CREATE INDEX idx_endpoint_property ON supply_endpoint (tenant_id, property_id, status);

CREATE TABLE dsp_endpoint (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  dsp_endpoint_id BYTEA CHECK (octet_length(dsp_endpoint_id) = 16) NOT NULL,
  bid_url VARCHAR(2048) NOT NULL,
  openrtb_profile VARCHAR(32) NOT NULL,
  callback_host_allowlist JSON NOT NULL,
  priority INT NOT NULL DEFAULT 0,
  timeout_ms BIGINT CHECK (timeout_ms BETWEEN 0 AND 4294967295) NOT NULL,
  status VARCHAR(16) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, dsp_endpoint_id)
);

CREATE INDEX idx_dsp_endpoint_status_priority ON dsp_endpoint (tenant_id, status, priority);

CREATE TABLE ssp_config_outbox (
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

CREATE INDEX idx_ssp_outbox_pending ON ssp_config_outbox (published_at, created_at);

CREATE TABLE publisher_subject (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  publisher_id BYTEA CHECK (octet_length(publisher_id) = 16) NOT NULL,
  subject_id BYTEA CHECK (octet_length(subject_id) = 16) NOT NULL,
  source_namespace VARCHAR(128) NULL,
  source_subject_hmac BYTEA CHECK (octet_length(source_subject_hmac) = 32) NULL,
  hmac_key_version INTEGER CHECK (hmac_key_version BETWEEN 0 AND 65535) NULL,
  status VARCHAR(16) NOT NULL,
  consent_version VARCHAR(64) NOT NULL,
  consent_purpose_mask NUMERIC(20,0) CHECK (consent_purpose_mask BETWEEN 0 AND 18446744073709551615) NOT NULL,
  issued_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  expires_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  revoked_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  PRIMARY KEY (tenant_id, publisher_id, subject_id),
  CONSTRAINT uq_publisher_subject_source UNIQUE (tenant_id, publisher_id, source_namespace, source_subject_hmac),

  CONSTRAINT fk_subject_publisher FOREIGN KEY (tenant_id, publisher_id)
    REFERENCES publisher (tenant_id, publisher_id)
);

CREATE INDEX idx_subject_expiry ON publisher_subject (tenant_id, expires_at);

CREATE TABLE ssp_identity_revocation (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  publisher_id BYTEA CHECK (octet_length(publisher_id) = 16) NOT NULL,
  subject_id BYTEA CHECK (octet_length(subject_id) = 16) NOT NULL,
  revocation_id BYTEA CHECK (octet_length(revocation_id) = 16) NOT NULL,
  gate_generation NUMERIC(20,0) CHECK (gate_generation BETWEEN 0 AND 18446744073709551615) NOT NULL,
  status VARCHAR(16) NOT NULL,
  requested_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  completed_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  PRIMARY KEY (tenant_id, revocation_id),
  CONSTRAINT uq_subject_revocation_generation UNIQUE (tenant_id, publisher_id, subject_id, gate_generation),
  CONSTRAINT fk_revocation_subject FOREIGN KEY (tenant_id, publisher_id, subject_id)
    REFERENCES publisher_subject (tenant_id, publisher_id, subject_id)
);

CREATE TABLE ssp_delivery_event (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  event_id BYTEA CHECK (octet_length(event_id) = 16) NOT NULL,
  source_event_key BYTEA CHECK (octet_length(source_event_key) = 32) NOT NULL,
  event_type VARCHAR(24) NOT NULL,
  auction_id VARCHAR(128) NOT NULL,
  bid_id VARCHAR(128) NOT NULL,
  imp_id VARCHAR(128) NOT NULL,
  publisher_id BYTEA CHECK (octet_length(publisher_id) = 16) NOT NULL,
  property_id BYTEA CHECK (octet_length(property_id) = 16) NOT NULL,
  placement_id BYTEA CHECK (octet_length(placement_id) = 16) NOT NULL,
  dsp_id BYTEA CHECK (octet_length(dsp_id) = 16) NULL,
  creative_id BYTEA CHECK (octet_length(creative_id) = 16) NULL,
  currency CHAR(3) NULL,
  amount_micros BIGINT NULL CHECK (amount_micros IS NULL OR amount_micros >= 0),
  occurred_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  received_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  schema_version INTEGER CHECK (schema_version BETWEEN 0 AND 65535) NOT NULL,
  PRIMARY KEY (tenant_id, event_id),
  CONSTRAINT uq_ssp_event_source UNIQUE (tenant_id, source_event_key)
);

CREATE INDEX idx_ssp_event_auction ON ssp_delivery_event (tenant_id, auction_id, bid_id, imp_id, occurred_at);

CREATE INDEX idx_ssp_event_publisher_time ON ssp_delivery_event (tenant_id, publisher_id, occurred_at);

CREATE TABLE ssp_billable_outbox (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  event_id BYTEA CHECK (octet_length(event_id) = 16) NOT NULL,
  source_event_key BYTEA CHECK (octet_length(source_event_key) = 32) NOT NULL,
  dsp_id BYTEA CHECK (octet_length(dsp_id) = 16) NOT NULL,
  auction_id VARCHAR(128) NOT NULL,
  bid_id VARCHAR(128) NOT NULL,
  imp_id VARCHAR(128) NOT NULL,
  reservation_ref BYTEA CHECK (octet_length(reservation_ref) <= 2048) NOT NULL,
  burl_target_url VARCHAR(2048) NOT NULL,
  amount_micros BIGINT NOT NULL CHECK (amount_micros >= 0),
  currency CHAR(3) NOT NULL,
  occurred_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  attempt_count BIGINT CHECK (attempt_count BETWEEN 0 AND 4294967295) NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  status VARCHAR(16) NOT NULL,
  published_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  last_http_status INTEGER CHECK (last_http_status BETWEEN 0 AND 65535) NULL,
  last_error_sanitized VARCHAR(512) NULL,
  PRIMARY KEY (tenant_id, event_id),
  CONSTRAINT uq_ssp_billable_outbox_source UNIQUE (tenant_id, source_event_key),

  CONSTRAINT fk_ssp_billable_outbox_event FOREIGN KEY (tenant_id, event_id)
    REFERENCES ssp_delivery_event (tenant_id, event_id)
);

-- Keep delivered history out of the online claim index.
CREATE INDEX idx_ssp_billable_outbox_pending ON ssp_billable_outbox (tenant_id, next_attempt_at, event_id)
  WHERE published_at IS NULL AND status IN ('pending','sending');

CREATE TABLE publisher_payable_ledger (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  entry_id BYTEA CHECK (octet_length(entry_id) = 16) NOT NULL,
  idempotency_key BYTEA CHECK (octet_length(idempotency_key) = 32) NOT NULL,
  source_event_id BYTEA CHECK (octet_length(source_event_id) = 16) NOT NULL,
  publisher_id BYTEA CHECK (octet_length(publisher_id) = 16) NOT NULL,
  auction_id VARCHAR(128) NOT NULL,
  imp_id VARCHAR(128) NOT NULL,
  entry_type VARCHAR(16) NOT NULL,
  amount_micros BIGINT NOT NULL CHECK (amount_micros <> 0),
  reverses_entry_id BYTEA CHECK (octet_length(reverses_entry_id) = 16) NULL,
  currency CHAR(3) NOT NULL,
  publisher_policy_version NUMERIC(20,0) CHECK (publisher_policy_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  occurred_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  recorded_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, entry_id),
  CONSTRAINT uq_payable_ledger_idempotency UNIQUE (tenant_id, idempotency_key)
);

CREATE INDEX idx_payable_publisher_time ON publisher_payable_ledger (tenant_id, publisher_id, occurred_at);

-- 000002_ssp_control_plane.up.sql

ALTER TABLE publisher
  ADD COLUMN name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN published_version NUMERIC(20,0) CHECK (published_version BETWEEN 0 AND 18446744073709551615) NOT NULL DEFAULT 0;

ALTER TABLE property
  ADD COLUMN name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN published_version NUMERIC(20,0) CHECK (published_version BETWEEN 0 AND 18446744073709551615) NOT NULL DEFAULT 0;

ALTER TABLE auction_policy
  ADD COLUMN name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN status VARCHAR(16) NOT NULL DEFAULT 'draft',
  ADD COLUMN published_version NUMERIC(20,0) CHECK (published_version BETWEEN 0 AND 18446744073709551615) NOT NULL DEFAULT 0;

ALTER TABLE placement
  ADD COLUMN name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN width_px INTEGER CHECK (width_px BETWEEN 0 AND 65535) NOT NULL DEFAULT 0,
  ADD COLUMN height_px INTEGER CHECK (height_px BETWEEN 0 AND 65535) NOT NULL DEFAULT 0,
  ADD COLUMN allowed_origins JSON NULL,
  ADD COLUMN published_version NUMERIC(20,0) CHECK (published_version BETWEEN 0 AND 18446744073709551615) NOT NULL DEFAULT 0;

ALTER TABLE supply_endpoint
  ADD COLUMN name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN credential_sha256 BYTEA CHECK (octet_length(credential_sha256) = 32) NULL,
  ADD COLUMN allowed_origins JSON NULL,
  ADD COLUMN rate_limit_per_second BIGINT CHECK (rate_limit_per_second BETWEEN 0 AND 4294967295) NOT NULL DEFAULT 0,
  ADD COLUMN published_version NUMERIC(20,0) CHECK (published_version BETWEEN 0 AND 18446744073709551615) NOT NULL DEFAULT 0,
  ADD COLUMN updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP(6);

ALTER TABLE dsp_endpoint
  ADD COLUMN name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN published_version NUMERIC(20,0) CHECK (published_version BETWEEN 0 AND 18446744073709551615) NOT NULL DEFAULT 0;

ALTER TABLE ssp_config_outbox
  ADD COLUMN next_attempt_at TIMESTAMP(6) WITHOUT TIME ZONE NULL;

CREATE INDEX idx_ssp_outbox_tenant_pending ON ssp_config_outbox (tenant_id, published_at, next_attempt_at);

CREATE TABLE ssp_published_config (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  aggregate_type VARCHAR(32) NOT NULL,
  aggregate_id BYTEA CHECK (octet_length(aggregate_id) = 16) NOT NULL,
  config_version NUMERIC(20,0) CHECK (config_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  payload JSON NOT NULL,
  published_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, aggregate_type, aggregate_id)
);

CREATE TABLE ssp_config_manifest (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  manifest_version NUMERIC(20,0) CHECK (manifest_version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  updated_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id)
);

CREATE TABLE dsp_endpoint_creative_whitelist (
  tenant_id BYTEA CHECK (octet_length(tenant_id) = 16) NOT NULL,
  dsp_endpoint_id BYTEA CHECK (octet_length(dsp_endpoint_id) = 16) NOT NULL,
  creative_id BYTEA CHECK (octet_length(creative_id) = 16) NOT NULL,
  asset_ref VARCHAR(128) NOT NULL,
  asset_sha256 BYTEA CHECK (octet_length(asset_sha256) = 32) NOT NULL,
  width_px INTEGER CHECK (width_px BETWEEN 0 AND 65535) NOT NULL,
  height_px INTEGER CHECK (height_px BETWEEN 0 AND 65535) NOT NULL,
  mime_type VARCHAR(32) NOT NULL,
  landing_url_host VARCHAR(255) NOT NULL,
  landing_url VARCHAR(2048) NOT NULL,
  status VARCHAR(16) NOT NULL,
  version NUMERIC(20,0) CHECK (version BETWEEN 0 AND 18446744073709551615) NOT NULL,
  synced_at TIMESTAMP(6) WITHOUT TIME ZONE NOT NULL,
  PRIMARY KEY (tenant_id, dsp_endpoint_id, creative_id)
);

CREATE INDEX idx_dsp_whitelist_endpoint ON dsp_endpoint_creative_whitelist (tenant_id, dsp_endpoint_id, status);

-- 000003_ssp_ledger.up.sql

ALTER TABLE publisher_payable_ledger
  ADD CONSTRAINT chk_publisher_payable_type CHECK (entry_type IN ('billable', 'reversal', 'adjustment')),
  ADD CONSTRAINT chk_publisher_payable_reversal CHECK ((entry_type = 'reversal') = (reverses_entry_id IS NOT NULL)),

  ADD CONSTRAINT fk_publisher_payable_reversal FOREIGN KEY (tenant_id, reverses_entry_id)
    REFERENCES publisher_payable_ledger (tenant_id, entry_id),
  ADD CONSTRAINT fk_publisher_payable_event FOREIGN KEY (tenant_id, source_event_id)
    REFERENCES ssp_delivery_event (tenant_id, event_id);

CREATE INDEX idx_publisher_payable_reversal ON publisher_payable_ledger (tenant_id, reverses_entry_id);

ALTER TABLE ssp_billable_outbox ADD CONSTRAINT chk_ssp_billable_outbox_status
  CHECK (status IN ('pending', 'sending', 'delivered', 'quarantined', 'rejected'));

ALTER TABLE ssp_billable_outbox
  ADD COLUMN resolved_at TIMESTAMP(6) WITHOUT TIME ZONE NULL,
  ADD COLUMN resolution_reason VARCHAR(512) NULL;

-- 000004_ssp_ledger_audit.up.sql

CREATE TABLE publisher_payable_audit (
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

  CONSTRAINT chk_payable_audit_action CHECK (action IN ('reversal')),
  CONSTRAINT fk_payable_audit_entry FOREIGN KEY (tenant_id, entry_id)
    REFERENCES publisher_payable_ledger (tenant_id, entry_id)
);

CREATE INDEX idx_payable_audit_entry ON publisher_payable_audit (tenant_id, entry_id, recorded_at);

COMMIT;
