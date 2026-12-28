package control

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

func projectionQuery(m sqlmock.Sqlmock) *sqlmock.ExpectedQuery {
	return m.ExpectQuery("FROM ssp_published_config WHERE tenant_id = .* ORDER BY").WithArgs(tenantKey).RowsWillBeClosed()
}
func publisherRows(name string) *sqlmock.Rows {
	return dataRow("publisher", resourceKey, 2, `{"name":"`+name+`","status":"active","version":2}`)
}

func TestRefreshDriverRecovery(t *testing.T) {
	snapshot.Reset()
	t.Cleanup(snapshot.Reset)
	s, m := driverStore(t)
	clock := func() *sqlmock.ExpectedQuery {
		return m.ExpectQuery("SELECT manifest_version FROM ssp_config_manifest WHERE tenant_id").WithArgs(tenantKey)
	}
	clock().WillReturnRows(sqlmock.NewRows([]string{"manifest_version"}))
	projectionQuery(m).WillReturnRows(publisherRows("first"))
	if err := s.RefreshPublished(t.Context()); err != nil {
		t.Fatal(err)
	}
	old, v, err := snapshot.Current()
	if err != nil || v != PublishConfigVersion(1) || old.Publishers[resourceID].Name != "first" {
		t.Fatal(v, err)
	}
	loads := snapshot.Loads()
	for _, rows := range []*sqlmock.Rows{nil, sqlmock.NewRows([]string{"empty"}), dataRow("truncated"), dataRow("publisher", resourceKey, 3, "{"), dataRow("property", parentKey, 1, `{"status":"active"}`), publisherRows("next").RowError(0, errDriver)} {
		if rows == nil {
			clock().WillReturnError(errDriver)
		} else {
			clock().WillReturnRows(dataRow(9))
			projectionQuery(m).WillReturnRows(rows)
		}
		if err := s.RefreshPublished(t.Context()); err == nil {
			t.Fatal("activated invalid projection")
		}
		if got, version, err := snapshot.Current(); err != nil || got != old || version != v || loads != snapshot.Loads() {
			t.Fatal("lost previous manifest", version, err)
		}
	}
	clock().WillReturnRows(dataRow(9))
	checkRestoredProjection(t, s, m, loads)
}

func TestPendingPublicationFailures(t *testing.T) {
	for _, step := range []string{"claim", "scan", "iterate", "clock", "init", "advance", "empty", "commit", "corrupt", "send"} {
		t.Run(step, func(t *testing.T) {
			s, m := driverStore(t)
			expectPending(m, step)
			switch step {
			case "empty":
				m.ExpectCommit()
			case "commit":
				m.ExpectCommit().WillReturnError(errDriver)
			default:
				m.ExpectRollback()
			}
			if step == "corrupt" || step == "send" {
				m.ExpectExec("UPDATE ssp_config_outbox SET last_failed_at .*valkey_publish_failed.*published_at IS NULL").WithArgs(tenantKey, resourceKey).WillReturnResult(sqlmock.NewResult(0, 1))
			}
			ok, err := s.PublishPending(t.Context(), &valkey.Client{})
			if ok {
				t.Fatal("unexpected delivery")
			}
			switch step {
			case "empty":
				if err != nil {
					t.Fatal(err)
				}
			case "scan", "send", "corrupt":
				fragment := map[string]string{"scan": "scan SSP", "send": "to Valkey", "corrupt": "decode published"}[step]
				if err == nil || !strings.Contains(err.Error(), fragment) {
					t.Fatal(err)
				}
			default:
				if !errors.Is(err, errDriver) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestListAndRetryFailedPublication(t *testing.T) {
	s, m := driverStore(t)
	now := time.Unix(100, 0).UTC()
	m.ExpectQuery("FROM ssp_config_outbox WHERE tenant_id = .*published_at IS NULL AND failed_attempts >= 5 ORDER BY created_at DESC LIMIT").WithArgs(tenantKey, 50).WillReturnRows(dataRow(resourceKey, "property", parentKey, 7, now, 5, now, "valkey_publish_failed"))
	events, err := s.ListOutbox(t.Context(), " FAILED ", 201)
	if err != nil || len(events) != 1 {
		t.Fatal(events, err)
	}
	e := events[0]
	if e.EventID != resourceID || e.AggregateID != parentID || e.AggregateVersion != 7 || e.LastFailedAt != now.Format(time.RFC3339Nano) || e.FailedAttempts != 5 || e.LastErrorSanitized != "valkey_publish_failed" {
		t.Fatal(e)
	}
	for _, n := range []int64{0, 1} {
		m.ExpectExec("UPDATE ssp_config_outbox SET failed_attempts = 0, .*published_at IS NULL").WithArgs(tenantKey, resourceKey).WillReturnResult(sqlmock.NewResult(0, n))
		err := s.RetryOutbox(t.Context(), e.EventID)
		if (n == 0 && !errors.Is(err, ErrNotFound)) || (n == 1 && err != nil) {
			t.Fatal(n, err)
		}
	}
}

func expectPending(m sqlmock.Sqlmock, step string) {
	m.ExpectBegin()
	claim := m.ExpectQuery("SELECT event_id FROM ssp_config_outbox WHERE tenant_id = .* LIMIT 64 FOR UPDATE SKIP LOCKED").WithArgs(tenantKey)
	switch step {
	case "claim":
		claim.WillReturnError(errDriver)
	case "scan":
		claim.WillReturnRows(dataRow(resourceKey, 1))
	case "iterate":
		claim.WillReturnRows(dataRow(resourceKey).RowError(0, errDriver))
	default:
		empty := step == "empty" || step == "commit" || step == "init"
		if empty {
			claim.WillReturnRows(sqlmock.NewRows([]string{"event_id"}))
		} else {
			claim.WillReturnRows(dataRow(resourceKey))
		}
		clock := m.ExpectQuery("SELECT manifest_version FROM ssp_config_manifest WHERE tenant_id = .* FOR UPDATE").WithArgs(tenantKey)
		if step == "clock" {
			clock.WillReturnError(errDriver)
			break
		}
		if empty {
			clock.WillReturnRows(sqlmock.NewRows([]string{"version"}))
			initVersion := m.ExpectExec("INSERT INTO ssp_config_manifest").WithArgs(tenantKey, 1)
			if step == "init" {
				initVersion.WillReturnError(errDriver)
				return
			}
			initVersion.WillReturnResult(sqlmock.NewResult(0, 1))
			projectionQuery(m).WillReturnRows(sqlmock.NewRows([]string{"empty"}))
			return
		}
		clock.WillReturnRows(dataRow(4))
		advance := m.ExpectExec("UPDATE ssp_config_manifest SET manifest_version").WithArgs(5, tenantKey)
		if step == "advance" {
			advance.WillReturnError(errDriver)
			break
		}
		advance.WillReturnResult(sqlmock.NewResult(0, 1))
		if step == "corrupt" {
			projectionQuery(m).WillReturnRows(dataRow("publisher", resourceKey, 2, "{"))
		} else {
			projectionQuery(m).WillReturnRows(publisherRows("live"))
		}
	}

}

func checkRestoredProjection(t *testing.T, s *SQLStore, m sqlmock.Sqlmock, loads uint64) {
	t.Helper()
	projectionQuery(m).WillReturnRows(publisherRows("next"))
	if err := s.RefreshPublished(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, version, err := snapshot.Current(); err != nil || got.Publishers[resourceID].Name != "next" || version != PublishConfigVersion(9) || snapshot.Loads() != loads+1 {
		t.Fatal(version, err)
	}

}
