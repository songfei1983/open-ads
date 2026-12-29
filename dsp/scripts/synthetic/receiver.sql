-- Disposable receiver only. One irreversible operation per pinned assignment.
CREATE TABLE intents (
 target BINARY(64) PRIMARY KEY,
 claim VARBINARY(64) NOT NULL UNIQUE,
 receipt BINARY(64) NULL
) ENGINE=InnoDB;
