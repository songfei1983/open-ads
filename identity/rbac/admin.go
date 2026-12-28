package rbac

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
)

type page struct {
	resource      string
	limit         int
	after, detail ID
}

func (h synthetic) cursor(p Principal, resource string, id ID) string {
	mac := hmac.New(sha256.New, h.cursorKey[:])
	mac.Write(p.Tenant[:])
	mac.Write(p.Actor[:])
	mac.Write(p.Membership[:])
	mac.Write(binary.BigEndian.AppendUint64(nil, p.Epoch))
	mac.Write([]byte(resource))
	mac.Write(id[:])
	return base64.RawURLEncoding.EncodeToString(mac.Sum(id[:]))
}

func (h synthetic) parsePage(r *http.Request, p Principal, resource string) (page, int) {
	q := page{resource: resource, limit: 25}
	if raw := r.PathValue("id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil || id.String() != raw || id == uuid.Nil {
			return q, 404
		}
		q.detail = ID(id)
		if r.URL.RawQuery != "" {
			return q, 400
		}
		return q, 0
	}
	return h.pageParams(q, p, r.URL.RawQuery)
}
func (h synthetic) pageParams(q page, p Principal, query string) (page, int) {
	v, err := url.ParseQuery(query)
	if err != nil {
		return q, 400
	}
	for k, values := range v {
		if len(values) != 1 {
			return q, 400
		}
		switch k {
		case "limit":
			q.limit, err = strconv.Atoi(values[0])
			if err != nil || q.limit < 1 || q.limit > 100 {
				return q, 400
			}
		case "cursor":
			raw, err := base64.RawURLEncoding.DecodeString(values[0])
			if err != nil || len(raw) != 48 {
				return q, 400
			}
			q.after = ID(raw[:16])
			if !hmac.Equal([]byte(h.cursor(p, q.resource, q.after)), []byte(values[0])) {
				return q, 400
			}
		default:
			return q, 400
		}
	}
	return q, 0
}

type record struct {
	ID           uuid.UUID  `json:"id"`
	Version      uint64     `json:"version"`
	State        string     `json:"state"`
	Name         string     `json:"name,omitempty"`
	Kind         string     `json:"kind,omitempty"`
	Parent       *uuid.UUID `json:"parent_id,omitempty"`
	Organization *uuid.UUID `json:"organization_id,omitempty"`
	Actor        *uuid.UUID `json:"principal_id,omitempty"`
	Membership   *uuid.UUID `json:"membership_id,omitempty"`
	Role         string     `json:"role,omitempty"`
	Scope        string     `json:"scope_type,omitempty"`
	Target       *uuid.UUID `json:"scope_id,omitempty"`
}

func (h synthetic) catalog(w http.ResponseWriter, r *http.Request, s Session, resource string) {
	q, status := h.parsePage(r, s.Subject, resource)
	if status != 0 {
		catalogError(w, status)
		return
	}
	rows, status := h.list(r.Context(), s, q)
	if status != 0 {
		catalogError(w, status)
		return
	}
	var body any
	if q.detail != (ID{}) {
		if len(rows) != 1 {
			catalogError(w, 404)
			return
		}
		w.Header().Set("ETag", strconv.Quote(strconv.FormatUint(rows[0].Version, 10)))
		body = rows[0]
	} else {
		result := map[string]any{"items": rows}
		if len(rows) > q.limit {
			result["items"] = rows[:q.limit]
			result["next_cursor"] = h.cursor(s.Subject, resource, ID(rows[q.limit-1].ID))
		}
		body = result
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		return
	}
}

func catalogError(w http.ResponseWriter, status int) {
	writeFailure(w, status, map[int]string{400: "bad_request", 403: "forbidden", 404: "not_found", 503: "unavailable"}[status])
}

var catalogs = map[string]struct{ action, query string }{
	"organizations": {"organization.read", "SELECT id,version,revoked_at IS NOT NULL,name,kind,parent_id FROM organization WHERE tenant_id=?"},
	"memberships":   {"membership.read", "SELECT id,version,revoked_at IS NOT NULL,principal_id,organization_id FROM membership WHERE tenant_id=?"},
	"role-bindings": {"binding.read", "SELECT id,version,revoked_at IS NOT NULL,membership_id,role_name,scope_type,scope_id FROM role_binding WHERE tenant_id=?"},
}

func (h synthetic) list(ctx context.Context, s Session, q page) (items []record, status int) {
	p := s.Subject
	deny := 403
	if q.detail != (ID{}) {
		deny = 404
	}
	g := Binding{"tenant_admin", "tenant", p.Tenant}
	if p.Service || !hasGrant(s, g) || !Eligible(p, g, "tenant", p.Tenant, catalogs[q.resource].action) {
		return nil, deny
	}
	if h.repo.DB == nil {
		return nil, 503
	}
	tx, err := h.repo.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, 503
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			items, status = nil, 503
		}
	}()
	var epoch uint64
	if err := tx.QueryRowContext(ctx, "SELECT epoch FROM tenant WHERE tenant_id=? LOCK IN SHARE MODE", p.Tenant[:]).Scan(&epoch); err != nil {
		return nil, 503
	}
	if epoch != p.Epoch || !time.Now().Before(s.Expires) {
		return nil, deny
	}
	switch liveAdmin(ctx, tx, p.Tenant, p.Actor[:], p.Membership[:], p.Organization[:], p.Kind) {
	case 404:
		return nil, deny
	case 503:
		return nil, 503
	}
	return queryRecords(ctx, tx, p.Tenant, q)
}

func queryRecords(ctx context.Context, tx *sql.Tx, tenant ID, q page) (result []record, status int) {
	query := catalogs[q.resource].query
	args := []any{tenant[:]}
	if q.detail != (ID{}) {
		query += " AND id=?"
		args = append(args, q.detail[:])
	} else {
		query += " AND id>? ORDER BY id LIMIT ?"
		args = append(args, q.after[:], q.limit+1)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 503
	}
	defer func() {
		if err := rows.Close(); err != nil {
			result, status = nil, 503
		}
	}()
	items := make([]record, 0)
	for rows.Next() {
		var item record
		var revoked bool
		dest := []any{&item.ID, &item.Version, &revoked}
		switch q.resource {
		case "organizations":
			dest = append(dest, &item.Name, &item.Kind, &item.Parent)
		case "memberships":
			dest = append(dest, &item.Actor, &item.Organization)
		case "role-bindings":
			dest = append(dest, &item.Membership, &item.Role, &item.Scope, &item.Target)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, 503
		}
		item.State = "active"
		if revoked {
			item.State = "revoked"
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		return nil, 503
	}
	return items, 0
}
