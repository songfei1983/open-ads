package rbac

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// These two create contracts accept flat string objects only. Reject duplicate
// and unknown keys before hashing so clients cannot disagree on the payload.
func fields(r *http.Request) (map[string]string, error) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" {
		return nil, ErrHidden
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(raw) > 4096 || !utf8.Valid(raw) {
		return nil, ErrHidden
	}
	return decodeFields(json.NewDecoder(bytes.NewReader(raw)))
}
func decodeFields(d *json.Decoder) (map[string]string, error) {
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil, ErrHidden
	}
	values := map[string]string{}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, ErrHidden
		}
		value, err := d.Token()
		str, ok := value.(string)
		if _, dup := values[name]; dup || err != nil || !ok {
			return nil, ErrHidden
		}
		values[name] = str
	}
	if _, err := d.Token(); err != nil {
		return nil, ErrHidden
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, ErrHidden
	}
	return values, nil
}

func parseUUID(raw string) *uuid.UUID {
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil || raw != id.String() {
		return nil
	}
	return &id
}

func creation(resource string, v map[string]string) (record, bool) {
	item := record{Version: 1, State: "active"}
	if resource == "role-bindings" {
		return grantFields(item, v)
	}
	if resource == "memberships" {
		item.Actor, item.Organization = parseUUID(v["principal_id"]), parseUUID(v["organization_id"])
		return item, len(v) == 2 && item.Actor != nil && item.Organization != nil
	}
	item.Name, item.Kind = v["name"], v["kind"]
	if strings.TrimSpace(item.Name) == "" || utf8.RuneCountInString(item.Name) > 128 {
		return item, false
	}
	if item.Kind != "agency" && item.Kind != "advertiser" && item.Kind != "publisher" {
		return item, false
	}
	if parent, ok := v["parent_id"]; ok {
		item.Parent = parseUUID(parent)
		return item, len(v) == 3 && item.Parent != nil
	}
	return item, len(v) == 2
}

func (h synthetic) create(w http.ResponseWriter, r *http.Request, s Session, resource string) {
	p := s.Subject
	g := Binding{"tenant_admin", "tenant", p.Tenant}
	action := strings.TrimSuffix(catalogs[resource].action, ".read") + ".manage"
	if p.Service || !hasGrant(s, g) || !Eligible(p, g, "tenant", p.Tenant, action) {
		catalogError(w, 403)
		return
	}
	key := parseUUID(r.Header.Get("Idempotency-Key"))
	values, err := fields(r)
	item, ok := creation(resource, values)
	if err != nil || !ok || key == nil || len(r.Header.Values("Idempotency-Key")) != 1 {
		catalogError(w, 400)
		return
	}
	canonical, err := json.Marshal(values)
	if err != nil {
		catalogError(w, 400)
		return
	}
	digest := sha256.Sum256(append([]byte(resource), canonical...))
	status := h.insert(r.Context(), s, *key, digest, &item, resource)
	h.created(w, r, p, resource, status, item)
}
func (h synthetic) created(w http.ResponseWriter, r *http.Request, p Principal, resource string, status int, item record) {
	if status == 202 {
		w.WriteHeader(202)
		return
	}
	if status == 201 && resource == "role-bindings" && h.fence != nil && h.fence.Recover(r.Context(), p.Tenant) != nil {
		writeFailure(w, 503, "grant_committed_fence_pending")
		return
	}
	if status == 409 {
		writeFailure(w, 409, "conflict")
		return
	}
	if status != 201 {
		catalogError(w, status)
		return
	}
	w.Header().Set("ETag", `"1"`)
	w.WriteHeader(201)
	if err := json.NewEncoder(w).Encode(item); err != nil {
		return
	}
}

func (h synthetic) insert(ctx context.Context, s Session, key uuid.UUID, digest [32]byte, item *record, resource string) (status int) {
	if h.repo.DB == nil {
		return 503
	}
	tx, err := h.repo.DB.BeginTx(ctx, nil)
	if err != nil {
		return 503
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			status = 503
		}
	}()
	p := s.Subject
	if code := checkCreator(ctx, tx, s); code != 0 {
		return code
	}
	if resource == "role-bindings" {
		code := grant(ctx, tx, p, key, digest, item)
		if code != 201 && code != 202 {
			return code
		}
		if tx.Commit() != nil {
			return 503
		}
		return code
	}
	if code := receipt(ctx, tx, p, key, digest, item); code != 0 {
		return code
	}
	item.ID = uuid.New()
	if code := saveResource(ctx, tx, p.Tenant, item); code != 0 {
		return code
	}
	if err := recordCreation(ctx, tx, p, key, digest, item.ID, resource); err != nil {
		return 503
	}
	if tx.Commit() != nil {
		return 503
	}
	return 201
}

func receipt(ctx context.Context, tx *sql.Tx, p Principal, key uuid.UUID, digest [32]byte, item *record) int {
	var previous []byte
	err := tx.QueryRowContext(ctx, `SELECT request_digest,resource_id FROM creation_receipt
 WHERE tenant_id=? AND actor_id=? AND request_key=?`, p.Tenant[:], p.Actor[:], key[:]).Scan(&previous, &item.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	if err != nil || len(previous) != 32 || item.ID == uuid.Nil {
		return 503
	}
	if !bytes.Equal(previous, digest[:]) {
		return 409
	}
	table := "organization"
	if item.Actor != nil {
		table = "membership"
	}
	var version uint64
	err = tx.QueryRowContext(ctx, "SELECT version FROM "+table+" WHERE tenant_id=? AND id=? AND revoked_at IS NULL", p.Tenant[:], item.ID[:]).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 409
	}
	if err != nil {
		return 503
	}
	if version != item.Version {
		return 409
	}
	return 201
}

func saveResource(ctx context.Context, tx *sql.Tx, tenant ID, item *record) int {
	var res sql.Result
	var err error
	switch {
	case item.Actor != nil:
		res, err = tx.ExecContext(ctx, `INSERT INTO membership(tenant_id,id,principal_id,organization_id)
 SELECT p.tenant_id,?,p.id,o.id FROM principal p JOIN organization o ON o.tenant_id=p.tenant_id
 WHERE p.tenant_id=? AND p.id=? AND o.id=? AND p.revoked_at IS NULL AND o.revoked_at IS NULL
 AND NOT EXISTS(SELECT 1 FROM membership m WHERE m.tenant_id=p.tenant_id AND m.principal_id=p.id AND m.organization_id=o.id AND m.revoked_at IS NULL)`, item.ID[:], tenant[:], item.Actor[:], item.Organization[:])
	case item.Parent != nil:
		res, err = tx.ExecContext(ctx, `INSERT INTO organization(tenant_id,id,name,kind,parent_id)
 SELECT tenant_id,?,?,?,id FROM organization WHERE tenant_id=? AND id=? AND revoked_at IS NULL`, item.ID[:], item.Name, item.Kind, tenant[:], item.Parent[:])
	default:
		res, err = tx.ExecContext(ctx, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,?,?)", tenant[:], item.ID[:], item.Name, item.Kind)
	}
	if err != nil {
		return 503
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 503
	}
	if n != 1 {
		return 404
	}
	return 0
}

func recordCreation(ctx context.Context, tx *sql.Tx, p Principal, key uuid.UUID, digest [32]byte, id uuid.UUID, resource string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO creation_receipt(tenant_id,actor_id,request_key,request_digest,resource_id) VALUES (?,?,?,?,?)", p.Tenant[:], p.Actor[:], key[:], digest[:], id[:])
	if err != nil {
		return err
	}
	event, request := uuid.New(), uuid.New()
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_event(tenant_id,id,actor_id,request_id,action_name,resource_type,resource_id,policy_version,outcome,change_kind,occurred_at)
 VALUES(?,?,?,?,?,?,?,1,'allow','create',UTC_TIMESTAMP(6))`, p.Tenant[:], event[:], p.Actor[:], request[:], resource+".create", resource, id[:])
	return err
}

func checkCreator(ctx context.Context, tx *sql.Tx, s Session) int {
	p := s.Subject
	var epoch uint64
	if err := tx.QueryRowContext(ctx, "SELECT epoch FROM tenant WHERE tenant_id=? FOR UPDATE", p.Tenant[:]).Scan(&epoch); err != nil {
		return 503
	}
	if epoch != p.Epoch || !time.Now().Before(s.Expires) {
		return 403
	}
	switch liveAdmin(ctx, tx, p.Tenant, p.Actor[:], p.Membership[:], p.Organization[:], p.Kind) {
	case 404:
		return 403
	case 503:
		return 503
	}
	return 0
}

func grantFields(item record, v map[string]string) (record, bool) {
	item.Membership, item.Target = parseUUID(v["membership_id"]), parseUUID(v["scope_id"])
	item.Role, item.Scope = v["role"], v["scope_type"]
	rule, ok := rules[item.Role]
	return item, len(v) == 4 && ok && rule.scope == item.Scope && item.Membership != nil && item.Target != nil
}
