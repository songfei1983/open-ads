package rbac

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
)

//go:embed organization.sql
var lookupSQL string

// SQLRepository rechecks the live membership, epoch and permission
// in the same statement as the read. It does not accept raw request fields.
type SQLRepository struct{ DB *sql.DB }

func (s SQLRepository) Lookup(ctx context.Context, p Principal, id ID) (Organization, error) {
	if s.DB == nil {
		return Organization{}, ErrUnavailable
	}
	kind := "human"
	if p.Service {
		kind = "service"
	}
	row := Organization{Tenant: p.Tenant, ID: id}
	err := s.DB.QueryRowContext(ctx, lookupSQL, p.Tenant[:], p.Epoch, id[:], p.Membership[:], p.Actor[:], p.Organization[:], p.Kind, kind, p.ReadGrant.Role, p.ReadGrant.Scope, p.ReadGrant.Target[:]).Scan(&row.Name, &row.Kind, &row.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return Organization{}, ErrHidden
	}
	if err != nil {
		return Organization{}, ErrUnavailable
	}
	return row, nil
}
