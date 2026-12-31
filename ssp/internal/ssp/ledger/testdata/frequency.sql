-- Isolated frequency_supply only. No subject, raw event token or payment credential.
CREATE TABLE fc_acceptance (
 tenant_id BINARY(16), event_id BINARY(16), opportunity BINARY(16) NOT NULL,
 hold_ref BINARY(32) NOT NULL, gen BIGINT UNSIGNED NOT NULL, policy_ver BIGINT UNSIGNED NOT NULL,
 auction_id VARBINARY(255) NOT NULL, imp_id VARBINARY(255) NOT NULL, bid_id VARBINARY(255) NOT NULL,
 binding BINARY(32) NOT NULL, accepted_ns BIGINT NOT NULL, deadline_ns BIGINT NOT NULL,
 PRIMARY KEY(tenant_id,event_id), UNIQUE(tenant_id,opportunity), UNIQUE(tenant_id,hold_ref),
 CHECK(accepted_ns<deadline_ns AND gen>0 AND policy_ver>0)
) ENGINE=InnoDB;
