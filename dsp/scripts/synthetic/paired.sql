-- Additional constraints on the two disposable primaries, never a new authority.
ALTER TABLE synthetic_stream ADD sealed_scope BINARY(32) NULL,
 ADD sealed_source VARBINARY(3) NULL;
CREATE TRIGGER clear_paired_scope BEFORE UPDATE ON synthetic_stream
FOR EACH ROW SET NEW.sealed_scope=IF(NEW.sealed_revision IS NULL,NULL,NEW.sealed_scope),
 NEW.sealed_source=IF(NEW.sealed_revision IS NULL,NULL,NEW.sealed_source);
