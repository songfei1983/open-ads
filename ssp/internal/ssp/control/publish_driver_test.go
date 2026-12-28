package control

import (
	"bytes"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

var (
	tenantKey   = bytes.Repeat([]byte{1}, 16)
	resourceKey = bytes.Repeat([]byte{2}, 16)
	parentKey   = bytes.Repeat([]byte{3}, 16)
	policyKey   = bytes.Repeat([]byte{4}, 16)
	resourceID  = hex.EncodeToString(resourceKey)
	parentID    = hex.EncodeToString(parentKey)
	policyID    = hex.EncodeToString(policyKey)
	errDriver   = errors.New("control driver offline")
)

func driverStore(t *testing.T) (*SQLStore, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	s, err := NewSQLStore(db, hex.EncodeToString(tenantKey))
	if err != nil {
		t.Fatal(err)
	}
	return s, m
}

func dataRow(values ...driver.Value) *sqlmock.Rows {
	return sqlmock.NewRows(make([]string, len(values))).AddRow(values...)
}

type projectionFields map[string]any

func (fields projectionFields) Match(v driver.Value) bool {
	raw, ok := v.([]byte)
	var got map[string]any
	if !ok || json.Unmarshal(raw, &got) != nil {
		return false
	}
	for k, want := range fields {
		if got[k] != want {
			return false
		}
	}
	return true
}

func expectLock(m sqlmock.Sqlmock, kind string) *sqlmock.ExpectedQuery {
	m.ExpectBegin()
	return m.ExpectQuery("SELECT version, status FROM "+kind+" WHERE tenant_id = .* FOR UPDATE").WithArgs(tenantKey, resourceKey)
}

func expectProjection(m sqlmock.Sqlmock, kind string, fields projectionFields) *sqlmock.ExpectedExec {
	fields["id"] = resourceID
	fields["version"] = float64(3)
	fields["status"] = "paused"
	return m.ExpectExec("INSERT INTO ssp_published_config").WithArgs(tenantKey, kind, resourceKey, 3, fields)
}

func expectEvent(m sqlmock.Sqlmock, kind string) *sqlmock.ExpectedExec {
	return m.ExpectExec("INSERT INTO ssp_config_outbox").WithArgs(sqlmock.AnyArg(), tenantKey, kind, resourceKey, 3)
}

func TestPublishDriverBoundaries(t *testing.T) {
	for _, step := range []string{"missing", "lock", "stale", "update", "zero", "read", "projection", "event", "commit", "success"} {
		t.Run(step, func(t *testing.T) {
			s, m := driverStore(t)
			want := expectPublisherWrites(m, step)
			switch step {
			case "commit":
				m.ExpectCommit().WillReturnError(errDriver)
			case "success":
				m.ExpectCommit()
				want = nil
			default:
				m.ExpectRollback()
			}
			version, err := s.Publish(t.Context(), "publisher", resourceID, 2)
			if !errors.Is(err, want) || (want != nil && version != "") || (want == nil && version != "00000000000000000003") {
				t.Fatalf("version=%q err=%v", version, err)
			}
		})
	}
}

func TestPublishDependencies(t *testing.T) {
	digest := bytes.Repeat([]byte{7}, 32)
	for _, tc := range []struct {
		kind            string
		source, payload []driver.Value
		fields          projectionFields
	}{
		{"property", []driver.Value{parentKey}, []driver.Value{parentKey, "site", "site", "site.test", "paused"}, projectionFields{"publisher_id": parentID}},
		{"auction_policy", nil, []driver.Value{"policy", 1, "dsp_priority_then_ssp_hash", "strict", "exact_match", "paused"}, projectionFields{"name": "policy"}},
		{"placement", []driver.Value{parentKey, policyKey}, []driver.Value{parentKey, policyKey, "banner", "banner", 320, 50, 100, "USD", "consent_required", nil, "paused"}, projectionFields{"property_id": parentID, "auction_policy_id": policyID}},
		{"supply_endpoint", []driver.Value{parentKey, digest, "openrtb2.6"}, []driver.Value{parentKey, "supply", "openrtb2.6", digest, nil, 10, "paused"}, projectionFields{"credential_sha256": hex.EncodeToString(digest)}},
		{"dsp_endpoint", []driver.Value{`["example.test"]`}, []driver.Value{"bidder", "https://example.test", "openrtb2.6", `["example.test"]`, "", 1, 25, 10, 0, nil, "paused"}, projectionFields{"timeout_ms": float64(25)}},
	} {
		for _, fail := range []bool{false, true} {
			name := tc.kind
			if fail {
				name += "/read-error"
			}
			t.Run(name, func(t *testing.T) {
				s, m := driverStore(t)
				expectReferences(m, tc.kind, tc.source)
				m.ExpectExec("UPDATE "+tc.kind+" SET status").WithArgs("paused", 3, 3, tenantKey, resourceKey).WillReturnResult(sqlmock.NewResult(0, 1))
				read := m.ExpectQuery("FROM "+tc.kind+" WHERE tenant_id").WithArgs(tenantKey, resourceKey)
				if fail {
					read.WillReturnError(errDriver)
					m.ExpectRollback()
				} else {
					read.WillReturnRows(dataRow(tc.payload...))
					if tc.kind == "dsp_endpoint" {
						m.ExpectQuery("FROM dsp_endpoint_creative_whitelist").WithArgs(tenantKey, resourceKey).WillReturnRows(sqlmock.NewRows([]string{"creative_id"}))
					}
					expectProjection(m, tc.kind, tc.fields).WillReturnResult(sqlmock.NewResult(0, 1))
					expectEvent(m, tc.kind).WillReturnResult(sqlmock.NewResult(0, 1))
					m.ExpectCommit()
				}
				v, err := s.Publish(t.Context(), tc.kind, resourceID, 0)
				if fail {
					if !errors.Is(err, errDriver) || v != "" {
						t.Fatal(v, err)
					}
				} else if err != nil || v != PublishConfigVersion(3) {
					t.Fatal(v, err)
				}
			})
		}
	}
}

func TestPublishRejectsBeforeUpdate(t *testing.T) {
	for _, tc := range []struct {
		kind string
		row  *sqlmock.Rows
		code string
	}{
		{"supply_endpoint", dataRow(parentKey, nil, "old"), CodeUnsupportedProfile},
		{"supply_endpoint", dataRow(parentKey, nil, "openrtb2.6"), CodeBusinessRule},
		{"dsp_endpoint", dataRow("[]"), CodeBusinessRule},
		{"property", dataRow(parentKey), ""},
		{"placement", dataRow(parentKey, policyKey), ""},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s, m := driverStore(t)
			expectLock(m, tc.kind).WillReturnRows(dataRow(1, "draft"))
			m.ExpectQuery("FROM "+tc.kind+" WHERE tenant_id").WithArgs(tenantKey, resourceKey).WillReturnRows(tc.row)
			if tc.kind == "property" {
				m.ExpectQuery("published_version FROM publisher").WithArgs(tenantKey, parentKey).WillReturnRows(dataRow(0))
			}
			if tc.kind == "placement" {
				m.ExpectQuery("published_version FROM property").WithArgs(tenantKey, parentKey).WillReturnRows(sqlmock.NewRows([]string{"published_version"}))
			}
			m.ExpectRollback()
			v, err := s.Publish(t.Context(), tc.kind, resourceID, 1)
			var api *apiError
			if v != "" || (tc.code == "" && !errors.Is(err, ErrInvalidReference)) || (tc.code != "" && (!errors.As(err, &api) || api.code != tc.code || api.status != 422)) {
				t.Fatal(v, err)
			}
		})
	}
}

func expectReferences(m sqlmock.Sqlmock, kind string, source []driver.Value) {
	expectLock(m, kind).WillReturnRows(dataRow(2, "paused"))
	if source != nil {
		m.ExpectQuery("FROM "+kind+" WHERE tenant_id").WithArgs(tenantKey, resourceKey).WillReturnRows(dataRow(source...))
	}
	switch kind {
	case "property":
		m.ExpectQuery("SELECT published_version FROM publisher").WithArgs(tenantKey, parentKey).WillReturnRows(dataRow(1))
	case "supply_endpoint", "placement":
		m.ExpectQuery("SELECT published_version FROM property").WithArgs(tenantKey, parentKey).WillReturnRows(dataRow(1))
		if kind == "placement" {
			m.ExpectQuery("SELECT published_version FROM auction_policy").WithArgs(tenantKey, policyKey).WillReturnRows(dataRow(4))
		}
	}

}

func expectPublisherWrites(m sqlmock.Sqlmock, step string) error {
	lock := expectLock(m, "publisher")
	want := errDriver
	switch step {
	case "missing":
		lock.WillReturnRows(sqlmock.NewRows([]string{"version", "status"}))
		want = ErrNotFound
	case "lock":
		lock.WillReturnError(errDriver)
	case "stale":
		lock.WillReturnRows(dataRow(3, "active"))
		want = ErrVersionConflict
	default:
		lock.WillReturnRows(dataRow(2, "paused"))
		update := m.ExpectExec("UPDATE publisher SET status").WithArgs("paused", 3, 3, tenantKey, resourceKey)
		if step == "update" {
			update.WillReturnError(errDriver)
			break
		}
		if step == "zero" {
			update.WillReturnResult(sqlmock.NewResult(0, 0))
			want = ErrNotFound
			break
		}
		update.WillReturnResult(sqlmock.NewResult(0, 1))
		read := m.ExpectQuery("SELECT name, status FROM publisher").WithArgs(tenantKey, resourceKey)
		if step == "read" {
			read.WillReturnError(errDriver)
			break
		}
		read.WillReturnRows(dataRow("site", "paused"))
		projection := expectProjection(m, "publisher", projectionFields{"name": "site"})
		if step == "projection" {
			projection.WillReturnError(errDriver)
			break
		}
		projection.WillReturnResult(sqlmock.NewResult(0, 1))
		event := expectEvent(m, "publisher")
		if step == "event" {
			event.WillReturnError(errDriver)
			break
		}
		event.WillReturnResult(sqlmock.NewResult(0, 1))
	}
	return want
}
