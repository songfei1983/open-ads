//go:build rbaclive

package rbac

import (
	"encoding/json"
	"github.com/google/uuid"
	"testing"
)

func TestLiveDenial(t *testing.T) {
	db, run := liveDB(t)
	p, users, keys := seedRevocation(t, run, ID{94})
	h, err := NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{uuid.UUID(p.Organization).String(), uuid.NewString()} {
		w := removeHTTP(t.Context(), h, keys[2], "organizations/"+target, `"1"`)
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 404 || len(body) != 2 || body["code"] != "not_found" {
			t.Fatal("denial response", err)
		}
		request, err := uuid.Parse(body["request_id"])
		if err != nil {
			t.Fatal(err)
		}
		var n int
		err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM audit_event WHERE tenant_id=? AND actor_id=? AND request_id=?
 AND resource_id=? AND resource_type='organizations' AND outcome='deny' AND change_kind='none'`, p.Tenant[:], p.Actor[:], request[:], make([]byte, 16)).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	run("CREATE TRIGGER reject_denial BEFORE INSERT ON audit_event FOR EACH ROW SIGNAL SQLSTATE '45000'")
	w := removeHTTP(t.Context(), h, keys[2], "organizations/"+uuid.UUID(p.Organization).String(), `"1"`)
	run("DROP TRIGGER reject_denial")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	var n int
	err = db.QueryRowContext(t.Context(), "SELECT count(*) FROM tenant WHERE tenant_id=? AND epoch=2", p.Tenant[:]).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
