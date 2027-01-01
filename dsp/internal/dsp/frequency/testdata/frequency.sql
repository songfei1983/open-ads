-- Disposable frequency_live database only. One pre-provisioned hierarchy per subject.
CREATE TABLE fc_guard (
 tenant BINARY(16), subject_ref BINARY(32), gen BIGINT UNSIGNED NOT NULL,
 policy_ver BIGINT UNSIGNED NOT NULL, config_hash BINARY(32) NOT NULL, limits_json JSON NOT NULL,
 hot_epoch BINARY(16) NULL, frozen BOOLEAN NOT NULL DEFAULT FALSE, PRIMARY KEY(tenant,subject_ref)
) ENGINE=InnoDB;

CREATE TABLE fc_hold (
 tenant BINARY(16), opportunity BINARY(16), subject_ref BINARY(32) NOT NULL,
 auction BINARY(16) NOT NULL, imp BINARY(16) NOT NULL, bid BINARY(16) NOT NULL,
 gen BIGINT UNSIGNED NOT NULL, policy_ver BIGINT UNSIGNED NOT NULL,
 receipt BINARY(32) NOT NULL, earliest BIGINT NOT NULL, deadline BIGINT NOT NULL,
 pending_at BIGINT NOT NULL, phase VARCHAR(20) NOT NULL DEFAULT 'held',
 CHECK(phase IN ('held','expired_pending','committed','released')),
 CHECK(earliest<deadline AND deadline<=pending_at),
 PRIMARY KEY(tenant,opportunity), UNIQUE(tenant,auction,imp,bid),
 FOREIGN KEY(tenant,subject_ref) REFERENCES fc_guard(tenant,subject_ref),
 INDEX(tenant,subject_ref,phase,pending_at)
) ENGINE=InnoDB;

CREATE TABLE fc_allocation (
 tenant BINARY(16), opportunity BINARY(16), lvl TINYINT, resource_id BINARY(16),
 starts BIGINT, ends BIGINT NOT NULL, cap_count INT UNSIGNED NOT NULL,
 used BOOLEAN NOT NULL DEFAULT FALSE, committed_after BIGINT UNSIGNED NOT NULL DEFAULT 0,
 cap_at_commit INT UNSIGNED NOT NULL DEFAULT 0, overage BIGINT UNSIGNED NOT NULL DEFAULT 0,
 CHECK(lvl BETWEEN 1 AND 3 AND starts<ends AND cap_count>0),
 PRIMARY KEY(tenant,opportunity,lvl,starts),
 FOREIGN KEY(tenant,opportunity) REFERENCES fc_hold(tenant,opportunity),
 INDEX(tenant,lvl,resource_id,starts,ends)
) ENGINE=InnoDB;

-- Source proofs and immutable historical results.
CREATE TABLE fc_fact (
 tenant BINARY(16), event_id BINARY(16), opportunity BINARY(16) NOT NULL,
 kind VARCHAR(16) NOT NULL, source_digest BINARY(32) NOT NULL,
 fact_at BIGINT NOT NULL, correction BOOLEAN NOT NULL DEFAULT FALSE,
 frozen BOOLEAN NOT NULL DEFAULT FALSE, max_overage BIGINT UNSIGNED NOT NULL DEFAULT 0,
 guard_gen BIGINT UNSIGNED NOT NULL DEFAULT 0, guard_policy BIGINT UNSIGNED NOT NULL DEFAULT 0, CHECK(kind IN ('accepted','no_acceptance')),
 PRIMARY KEY(tenant,event_id), UNIQUE(tenant,opportunity,kind),
 FOREIGN KEY(tenant,opportunity) REFERENCES fc_hold(tenant,opportunity)
) ENGINE=InnoDB;

CREATE TABLE fc_conflict (
 tenant BINARY(16), attempt BINARY(32), event_id BINARY(16) NOT NULL, opportunity BINARY(16) NOT NULL,
 PRIMARY KEY(tenant,attempt), FOREIGN KEY(tenant,opportunity) REFERENCES fc_hold(tenant,opportunity)
) ENGINE=InnoDB;
