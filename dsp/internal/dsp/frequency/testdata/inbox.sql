-- Isolated consentlive + frequencylive receiver only.
CREATE TABLE frequency_inbox(
 tenant VARBINARY(64), ticket BINARY(64), digest BINARY(32) NOT NULL,
 received BOOLEAN NOT NULL, closed BOOLEAN NOT NULL,
 request_binding BINARY(32), hold_digest BINARY(32), until_us BIGINT, consumed BOOLEAN NOT NULL DEFAULT FALSE,
 PRIMARY KEY(tenant,ticket), CHECK(received OR closed),
 CHECK(NOT received OR (hold_digest IS NOT NULL AND until_us IS NOT NULL)),
 CHECK(NOT consumed OR received)
) ENGINE=InnoDB;
