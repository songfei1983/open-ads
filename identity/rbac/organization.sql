SELECT o.name, o.kind, o.version
FROM organization o
JOIN tenant t ON t.tenant_id=o.tenant_id
JOIN membership m ON m.tenant_id=t.tenant_id
JOIN principal p ON p.tenant_id=t.tenant_id AND p.id=m.principal_id
JOIN organization home ON home.tenant_id=t.tenant_id AND home.id=m.organization_id
JOIN role_binding b ON b.tenant_id=t.tenant_id AND b.membership_id=m.id
WHERE t.tenant_id=? AND t.epoch=? AND o.id=? AND m.id=? AND p.id=?
  AND home.id=? AND home.kind=? AND p.kind=? AND b.role_name=? AND b.scope_type=? AND b.scope_id=?
  AND (p.kind='human' OR (p.kind='service' AND b.role_name='readonly' AND EXISTS (
    SELECT 1 FROM service_account sa WHERE sa.tenant_id=t.tenant_id AND sa.principal_id=p.id AND sa.revoked_at IS NULL)))
  AND o.revoked_at IS NULL AND m.revoked_at IS NULL AND p.revoked_at IS NULL
  AND home.revoked_at IS NULL AND b.revoked_at IS NULL
  AND ((b.role_name='tenant_admin' AND b.scope_type='tenant' AND b.scope_id=t.tenant_id)
    OR (b.role_name='readonly' AND b.scope_type='organization' AND b.scope_id=o.id))
LIMIT 1
