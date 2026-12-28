package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"github.com/google/uuid"
	"strings"
	"testing"
)

type grantDB struct {
	*voteDB
	digest []byte
}

func (d *grantDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *grantDB) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.HasPrefix(q, "SELECT a.id") {
		actor, home := ID{8}, ID{9}
		return &voteRows{[]driver.Value{actor[:], home[:], "human", "publisher", "publisher", int64(1), int64(1), int64(1)}}, nil
	}
	if strings.HasPrefix(q, "SELECT digest") {
		if d.digest == nil {
			return &emptyReceipt{}, nil
		}
		other := ID{7}
		return &voteRows{[]driver.Value{d.digest, other[:], other[:], true}}, nil
	}
	return d.voteDB.QueryContext(ctx, q, args)
}
func (d *grantDB) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(q, "INSERT INTO grant_request") {
		d.digest = args[2].Value.([]byte)
	}
	return d.voteDB.ExecContext(ctx, q, args)
}

func TestGrant(t *testing.T) {
	d := &grantDB{voteDB: &voteDB{}}
	db := sql.OpenDB(d)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s := sessionForTest()
	s.Grants = []Binding{{"tenant_admin", "tenant", s.Subject.Tenant}}
	key, request := uuid.NewString(), uuid.NewString()
	h, err := NewSyntheticHandler(db, map[string]Session{key: s})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"membership_id":"` + uuid.NewString() + `","role":"finance","scope_type":"organization","scope_id":"` + uuid.NewString() + `"}`
	submit := func(status int) { postResource(t, h, key, "role-bindings", request, body, status) }
	submit(202)
	postResource(t, h, key, "role-bindings", request, strings.Replace(body, "finance", "readonly", 1), 409)
	for _, fail := range []string{"INSERT INTO role_binding", "UPDATE grant_request", "UPDATE tenant", "INSERT INTO audit_event"} {
		d.fail = fail
		submit(503)
	}
	d.fail = ""
	submit(201)
}

func TestRecipient(t *testing.T) {
	id, other := uuid.New(), uuid.New()
	r := recipient{home: id, homeKind: "agency", targetKind: "advertiser", kind: "human"}
	for _, tc := range []struct {
		role, scope string
		want        bool
	}{
		{"tenant_admin", "tenant", false}, {"agency_operator", "advertiser", true},
		{"publisher_operator", "publisher", false}, {"advertiser_operator", "advertiser", false},
		{"reviewer", "advertiser", true}, {"unknown", "advertiser", false},
	} {
		if r.allowed(&record{Role: tc.role, Scope: tc.scope, Target: &other}) != tc.want {
			t.Fatal(tc.role)
		}
	}
	r.kind = "service"
	if r.allowed(&record{Role: "finance", Scope: "organization"}) {
		t.Fatal("service finance")
	}
}
