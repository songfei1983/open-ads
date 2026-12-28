package control

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/songfei1983/open-ads/identity/rbac"
)

func TestInventoryScope(t *testing.T) {
	for _, tc := range []struct {
		method          string
		version, status int
	}{
		{"GET", 0, 200}, {"POST", 1, 202}, {"POST", 3, 409}, {"POST", 0, 400},
	} {
		iam, im := driverStore(t)
		supply, sm := driverStore(t)
		demand, _ := driverStore(t)
		id := rbac.ID(tenantKey)
		pub := rbac.ID(parentKey)
		p := rbac.Principal{Tenant: id, Organization: pub, Actor: rbac.ID{4}, Membership: rbac.ID{5}, Epoch: 1, Kind: "publisher"}
		s := rbac.Session{Subject: p, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: pub}}}
		h, err := NewSyntheticInventoryHandler(iam.db, supply.db, demand.db, []rbac.ID{id}, map[string]rbac.Session{policyID: s})
		if err != nil {
			t.Fatal(err)
		}
		path := "/admin/v2/publishers/" + parentID + "/placements/" + resourceID
		if tc.method == "POST" {
			path += "/publish"
		}
		if tc.status != 400 {
			sm.ExpectBegin()
			sm.ExpectQuery("FROM tenant_fence").WithArgs(tenantKey, "supply").WillReturnRows(dataRow(1))
			im.ExpectQuery("SELECT t.epoch").WillReturnRows(dataRow(1, 1))
			im.ExpectQuery("SELECT 1 FROM tenant").WillReturnRows(dataRow(1))
			sm.ExpectQuery("FROM placement").WithArgs(tenantKey, resourceKey, parentKey).WillReturnRows(dataRow("slot", "active", 2, 2))
			expectReplay(sm, tc.method, tc.version)
			if tc.status == 409 {
				sm.ExpectRollback()
			} else {
				sm.ExpectCommit()
			}
		}
		r := httptest.NewRequestWithContext(t.Context(), tc.method, path, strings.NewReader(`{"version":`+strconv.Itoa(tc.version)+`}`))
		r.Header.Set("Authorization", "Bearer "+policyID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(tc.method, w.Code, w.Body.String())
		}
	}
}

func expectReplay(sm sqlmock.Sqlmock, method string, version int) {
	if method == "POST" {
		q := sm.ExpectQuery("FROM synthetic_placement_publish")
		if version == 1 {
			q.WillReturnRows(dataRow("version-2"))
		} else {
			q.WillReturnRows(sqlmock.NewRows([]string{"version"}))
		}
	}
}
