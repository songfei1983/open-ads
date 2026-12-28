//go:build rbaclive

package rbac

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestLiveRemove(t *testing.T) {
	db, run := liveDB(t)
	p, users, keys := seedRevocation(t, run, ID{71})
	other, _, _ := seedRevocation(t, run, ID{72})
	run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=? AND id=?", p.Tenant[:], IDBytes(2))
	run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=? AND id=?", p.Tenant[:], IDBytes(3))
	leaf := ID{11}
	for _, id := range []ID{p.Tenant, other.Tenant} {
		run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'leaf','publisher')", id[:], leaf[:])
	}
	h, err := NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	del := func(key, resource string, id ID, match string, want int) {
		t.Helper()
		w := removeHTTP(t.Context(), h, key, resource+"/"+uuid.UUID(id).String(), match)
		if w.Code != want {
			t.Fatalf("%s got %d want %d", resource, w.Code, want)
		}
	}
	del(keys[0], "memberships", ID{1}, `"1"`, 409)
	del(keys[0], "organizations", p.Organization, `"1"`, 409)
	del(keys[2], "memberships", ID{1}, `"1"`, 404)
	del(keys[0], "memberships", ID{3}, `"2"`, 412)
	run("CREATE TRIGGER reject_leaf BEFORE INSERT ON audit_event FOR EACH ROW SIGNAL SQLSTATE '45000'")
	del(keys[0], "memberships", ID{3}, `"1"`, 503)
	run("DROP TRIGGER reject_leaf")
	del(keys[0], "memberships", ID{3}, `"1"`, 204)
	del(keys[0], "organizations", leaf, `"1"`, 404)
	s := users[keys[0]]
	s.Subject.Epoch = 3
	users[keys[0]] = s
	h, err = NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	del(keys[0], "memberships", ID{3}, `"1"`, 404)
	del(keys[0], "organizations", leaf, `"1"`, 204)
	checkRemoved(t, db, p.Tenant, other.Tenant, leaf)
}

func checkRemoved(t *testing.T, db *sql.DB, a, b, leaf ID) {
	t.Helper()
	var first, second, n int
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT version FROM organization WHERE tenant_id=? AND id=?),
 (SELECT version FROM organization WHERE tenant_id=? AND id=?),
 (SELECT count(*) FROM audit_event WHERE tenant_id=? AND actor_id=? AND outcome='allow' AND change_kind='revoke')`,
		a[:], leaf[:], b[:], leaf[:], a[:], IDBytes(1)).Scan(&first, &second, &n)
	if err != nil || first != 2 || second != 1 || n != 2 {
		t.Fatal(err, first, second, n)
	}
}

func TestRaceGrantRemoval(t *testing.T) {
	db, run := liveDB(t)
	p, users, keys := seedRevocation(t, run, ID{73})
	run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=? AND id=?", p.Tenant[:], IDBytes(3))
	h, err := NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	body := `{"membership_id":"` + uuid.UUID(p.Membership).String() + `","role":"finance","scope_type":"organization","scope_id":"` + uuid.UUID(p.Organization).String() + `"}`
	postResource(t, h, keys[0], "role-bindings", key, body, 202)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admin/v2/role-bindings", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+keys[1])
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	done := make(chan int, 1)
	go func() { h.ServeHTTP(w, req); done <- w.Code }()
	removal := removeHTTP(t.Context(), h, keys[0], "memberships/"+uuid.UUID(p.Membership).String(), `"1"`).Code
	confirmation := <-done
	switch removal {
	case 204:
		if confirmation != 403 {
			t.Fatal(confirmation)
		}
	case 404:
		if confirmation != 201 {
			t.Fatal(confirmation)
		}
	default:
		t.Fatal(removal, confirmation)
	}
	var n int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM role_binding b JOIN membership m ON m.tenant_id=b.tenant_id AND m.id=b.membership_id WHERE m.tenant_id=? AND m.revoked_at IS NOT NULL AND b.revoked_at IS NULL`, p.Tenant[:]).Scan(&n)
	if err != nil || n != 0 {
		t.Fatal("dangling grant", err, n)
	}
}

func TestRevokeCreateReplay(t *testing.T) {
	db, run := liveDB(t)
	_, users, keys := seedRevocation(t, run, ID{96})
	token, key := keys[0], uuid.NewString()
	h, err := NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	const body = `{"name":"replay","kind":"agency"}`
	w := postResource(t, h, token, "organizations", key, body, 201)
	var row record
	if err := json.Unmarshal(w.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if code := removeHTTP(t.Context(), h, token, "organizations/"+row.ID.String(), `"1"`).Code; code != 204 {
		t.Fatal(code)
	}
	s := users[token]
	s.Subject.Epoch++
	users[token] = s
	h, err = NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	postResource(t, h, token, "organizations", key, body, 409)
}
