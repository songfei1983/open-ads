package control

import (
	"bytes"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

type whitelistState string

func (state whitelistState) Match(v driver.Value) bool {
	var endpoint snapshot.DSPEndpoint
	raw, ok := v.([]byte)
	return ok && json.Unmarshal(raw, &endpoint) == nil && endpoint.ID == resourceID && endpoint.Version == 3 && endpoint.CreativeWhitelist[parentID].ReviewState == string(state)
}

func expectRegistryLock(m sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
	m.ExpectBegin()
	return m.ExpectQuery("SELECT version, published_version FROM dsp_endpoint WHERE tenant_id = .* FOR UPDATE").WithArgs(tenantKey, resourceKey)
}

func TestRegistryPublication(t *testing.T) {
	hash := bytes.Repeat([]byte{8}, 32)
	entry := CreativeRegistration{CreativeID: parentID, AssetRef: "banner.png", AssetSHA256: hex.EncodeToString(hash), Width: 320, Height: 50, MIMEType: "image/png", LandingURLHost: "site.test", LandingURL: "https://site.test", Status: "active", Version: 4}
	for _, review := range []bool{false, true} {
		steps := []string{"missing", "draft", "write", "version", "whitelist", "outbox", "commit", "success"}
		if review {
			steps = append(steps, "audit", "unknown-creative")
		}
		for _, step := range steps {
			state := "pending"
			if review {
				state = "approved"
			}
			t.Run(state+"/"+step, func(t *testing.T) {
				s, m := driverStore(t)
				want := expectRegistryChange(m, step, state, hash, entry, review)
				if review {
					checkReviewResult(t, s, want)
				} else {
					n, err := s.UpsertCreativeRegistry(t.Context(), resourceID, []CreativeRegistration{entry})
					if !errors.Is(err, want) || (want != nil && n != 0) || (want == nil && n != 1) {
						t.Fatal(n, err)
					}
				}
			})
		}
	}
}

func TestRegistryAuditReads(t *testing.T) {
	s, m := driverStore(t)
	exists := func() *sqlmock.ExpectedQuery {
		return m.ExpectQuery("SELECT 1 FROM dsp_endpoint WHERE tenant_id").WithArgs(tenantKey, resourceKey)
	}
	now := time.Unix(123, 0).UTC()
	for _, filter := range []string{"", parentID} {
		exists().WillReturnRows(dataRow(1))
		args := []driver.Value{tenantKey, resourceKey}
		if filter != "" {
			args = append(args, parentKey)
		}
		m.ExpectQuery("FROM dsp_endpoint_creative_review WHERE tenant_id = .* ORDER BY review_id DESC LIMIT 500").WithArgs(args...).WillReturnRows(dataRow(10, parentKey, "approved", "ops", "ok", now)).RowsWillBeClosed()
		got, err := s.ListCreativeReviews(t.Context(), resourceID, filter)
		if err != nil || len(got.Reviews) != 1 || got.Reviews[0].CreativeID != parentID || got.Reviews[0].Reviewer != "ops" || got.Reviews[0].ReviewedAt != now.Format(time.RFC3339Nano) {
			t.Fatal(got, err)
		}
	}
	hash := bytes.Repeat([]byte{8}, 32)
	exists().WillReturnRows(dataRow(1))
	m.ExpectQuery("FROM dsp_endpoint_creative_whitelist WHERE tenant_id = .* ORDER BY creative_id").WithArgs(tenantKey, resourceKey).WillReturnRows(dataRow(parentKey, "banner.png", hash, 320, 50, "image/png", "site.test", "active", "approved", 4)).RowsWillBeClosed()
	got, err := s.ListCreativeWhitelist(t.Context(), resourceID)
	if err != nil || len(got.Whitelist) != 1 || got.Whitelist[0].CreativeID != parentID || got.Whitelist[0].AssetSHA256 != hex.EncodeToString(hash) || got.Whitelist[0].ReviewState != "approved" {
		t.Fatal(got, err)
	}
	exists().WillReturnRows(sqlmock.NewRows([]string{"one"}))
	if _, err := s.ListCreativeWhitelist(t.Context(), resourceID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	exists().WillReturnRows(sqlmock.NewRows([]string{"one"}))
	if _, err := s.ListCreativeReviews(t.Context(), resourceID, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func expectRegistryChange(m sqlmock.Sqlmock, step, state string, hash []byte, entry CreativeRegistration, review bool) error {
	lock := expectRegistryLock(m)
	want := errDriver
	switch step {
	case "missing":
		lock.WillReturnRows(sqlmock.NewRows([]string{"version", "published_version"}))
		want = ErrNotFound
	case "draft":
		lock.WillReturnRows(dataRow(2, 0))
		want = ErrRegistryNotReady
	default:
		lock.WillReturnRows(dataRow(2, 2))
		var write *sqlmock.ExpectedExec
		if review {
			q := m.ExpectQuery("SELECT 1 FROM dsp_endpoint_creative_whitelist .* FOR UPDATE").WithArgs(tenantKey, resourceKey, parentKey)
			if step == "unknown-creative" {
				q.WillReturnRows(sqlmock.NewRows([]string{"one"}))
				want = ErrNotFound
				break
			}
			q.WillReturnRows(dataRow(1))
			write = m.ExpectExec("UPDATE dsp_endpoint_creative_whitelist SET review_state").WithArgs("approved", tenantKey, resourceKey, parentKey)
		} else {
			write = m.ExpectExec("INSERT INTO dsp_endpoint_creative_whitelist .* ON DUPLICATE KEY UPDATE review_state").WithArgs(tenantKey, resourceKey, parentKey, entry.AssetRef, hash, 320, 50, "image/png", "site.test", "https://site.test", "active", "pending", 4)
		}
		if step == "write" {
			write.WillReturnError(errDriver)
			break
		}
		write.WillReturnResult(sqlmock.NewResult(0, 1))
		if review {
			audit := m.ExpectExec("INSERT INTO dsp_endpoint_creative_review").WithArgs(tenantKey, resourceKey, parentKey, "approved", "ops", "ok", sqlmock.AnyArg())
			if step == "audit" {
				audit.WillReturnError(errDriver)
				break
			}
			audit.WillReturnResult(sqlmock.NewResult(1, 1))
		}
		expectRegistryProjection(m, step, state, hash, entry)
	}
	switch step {
	case "success":
		m.ExpectCommit()
		want = nil
	case "commit":
		m.ExpectCommit().WillReturnError(errDriver)
	default:
		m.ExpectRollback()
	}
	return want
}
func expectRegistryProjection(m sqlmock.Sqlmock, step, state string, hash []byte, entry CreativeRegistration) {
	bump := m.ExpectExec("UPDATE dsp_endpoint SET version").WithArgs(3, 3, tenantKey, resourceKey)
	if step == "version" {
		bump.WillReturnError(errDriver)
		return
	}
	bump.WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectQuery("FROM dsp_endpoint WHERE tenant_id").WithArgs(tenantKey, resourceKey).WillReturnRows(dataRow("bid", "https://bid.test", "openrtb2.6", `["bid.test"]`, "", 1, 25, 0, 0, nil, "active"))
	q := m.ExpectQuery("FROM dsp_endpoint_creative_whitelist WHERE tenant_id").WithArgs(tenantKey, resourceKey)
	if step == "whitelist" {
		q.WillReturnError(errDriver)
		return
	}
	q.WillReturnRows(dataRow(parentKey, entry.AssetRef, hash, 320, 50, "image/png", "site.test", "https://site.test", "active", state, 4))
	m.ExpectExec("INSERT INTO ssp_published_config").WithArgs(tenantKey, "dsp_endpoint", resourceKey, 3, whitelistState(state)).WillReturnResult(sqlmock.NewResult(0, 1))
	event := expectEvent(m, "dsp_endpoint")
	if step == "outbox" {
		event.WillReturnError(errDriver)
		return
	}
	event.WillReturnResult(sqlmock.NewResult(0, 1))
}

func checkReviewResult(t *testing.T, s *SQLStore, want error) {
	t.Helper()
	r, err := s.ReviewCreative(t.Context(), resourceID, parentID, CreativeReviewDecision{Decision: "approve", Reviewer: " ops ", Note: "ok"})
	if !errors.Is(err, want) || (want != nil && r.Version != 0) || (want == nil && (r.Version != 3 || r.ReviewState != "approved" || r.CreativeID != parentID)) {
		t.Fatal(r, err)
	}
}
