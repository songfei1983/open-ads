-- Disposable IAM only. Provision and revoke with the tenant epoch protocol.
-- An old grant cannot follow a rebound role or a subsequent tenant epoch.
CREATE TABLE synthetic_ticket_grant (
 tenant_id BINARY(16) NOT NULL,
 binding_id BINARY(16) NOT NULL,
 ticket_id BINARY(16) NOT NULL,
 action_key VARBINARY(32) NOT NULL CHECK (action_key IN
 ('quality.ticket.decide','quality.ticket.appeal','quality.ticket.close')),
 epoch BIGINT UNSIGNED NOT NULL CHECK (epoch>0),
 revoked_at DATETIME(6),
 PRIMARY KEY (tenant_id,binding_id,ticket_id,action_key,epoch),
 FOREIGN KEY (tenant_id,binding_id) REFERENCES role_binding(tenant_id,id)
) ENGINE=InnoDB;
