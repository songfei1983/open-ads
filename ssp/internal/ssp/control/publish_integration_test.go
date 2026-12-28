package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

func publicationStore(t *testing.T) (*SQLStore, *valkey.Client) {
	t.Helper()
	dsn, addr := os.Getenv("SSP_MARIADB_TEST_DSN"), os.Getenv("SSP_VALKEY_TEST_ADDR")
	if dsn == "" || addr == "" {
		t.Skip("requires isolated SSP MariaDB and Valkey")
	}
	tenant, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	s, err := NewSQLStore(db, tenant)
	if err != nil {
		t.Fatal(err)
	}
	v := &valkey.Client{Address: addr, Username: os.Getenv("SSP_VALKEY_TEST_USER"), Password: os.Getenv("SSP_VALKEY_TEST_PASSWORD"), Timeout: 2 * time.Second}
	if err = s.EnsureTenant(t.Context(), "publication test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, delErr := v.Do(ctx, "DEL", "ssp:manifest:{"+tenant+"}"); delErr != nil {
			t.Error(delErr)
		}
		for _, table := range []string{"ssp_config_outbox", "ssp_config_manifest", "ssp_published_config", "dsp_endpoint_creative_review", "dsp_endpoint_creative_whitelist", "dsp_endpoint", "supply_endpoint", "placement", "auction_policy", "property", "publisher", "tenant"} {
			if _, delErr := db.ExecContext(ctx, "DELETE FROM "+table+" WHERE tenant_id=UNHEX(?)", tenant); delErr != nil {
				t.Error(delErr)
			}
		}
	})
	return s, v
}

func publishPlacementTree(t *testing.T, s *SQLStore) string {
	t.Helper()
	ctx := t.Context()
	pub, err := s.CreatePublisher(ctx, PublisherInput{Name: "original"})
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.CreateProperty(ctx, PropertyInput{PublisherID: pub.ID, Name: "site", Type: "site", ExternalID: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := s.CreateAuctionPolicy(ctx, AuctionPolicyInput{Name: "first price"})
	if err != nil {
		t.Fatal(err)
	}
	slot, err := s.CreatePlacement(ctx, PlacementInput{PropertyID: site.ID, AuctionPolicyID: policy.ID, Name: "banner", MediaType: "banner", Width: 728, Height: 90, FloorCPMMicros: 1200000, Currency: "USD", PrivacyPolicy: "consent_required", AllowedOrigins: []string{"https://example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Publish(ctx, AggregatePlacement, slot.ID, 1); !errors.Is(err, ErrInvalidReference) {
		t.Fatal(err)
	}
	if _, err = s.Publish(ctx, AggregateProperty, site.ID, 1); !errors.Is(err, ErrInvalidReference) {
		t.Fatal(err)
	}
	if _, err = s.LoadPublishedManifest(ctx); !errors.Is(err, ErrNoPublishedConfig) {
		t.Fatal(err)
	}
	for _, item := range [][2]string{{AggregatePublisher, pub.ID}, {AggregateProperty, site.ID}, {AggregateAuctionPolicy, policy.ID}, {AggregatePlacement, slot.ID}} {
		if _, err = s.Publish(ctx, item[0], item[1], 1); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Publish(ctx, item[0], item[1], 1); !errors.Is(err, ErrVersionConflict) {
			t.Fatal(err)
		}
	}
	return pub.ID
}

func readProjection(t *testing.T, s *SQLStore, v *valkey.Client) string {
	t.Helper()
	raw, err := v.Do(t.Context(), "GET", "ssp:manifest:{"+s.TenantID()+"}")
	if err != nil {
		t.Fatal(err)
	}
	data, ok := raw.(string)
	if !ok {
		t.Fatal("manifest missing")
	}
	version, payload, ok := strings.Cut(data, "\n")
	var envelope struct {
		Version     string
		PayloadHash string `json:"payload_hash"`
		Manifest    json.RawMessage
	}
	if !ok || len(version) != 20 || json.Unmarshal([]byte(payload), &envelope) != nil || envelope.Version != version || fmt.Sprintf("%x", sha256.Sum256(envelope.Manifest)) != envelope.PayloadHash {
		t.Fatal("invalid manifest envelope")
	}
	var live snapshot.Manifest
	if err = json.Unmarshal(envelope.Manifest, &live); err != nil {
		t.Fatal(err)
	}
	db, err := s.LoadPublishedManifest(t.Context())
	if err != nil || db.Version != version || !reflect.DeepEqual(*db, live) || len(live.Placements) != 1 {
		t.Fatal("projection mismatch", err)
	}
	return data
}

func TestPublishPlacementRecovery(t *testing.T) {
	s, v := publicationStore(t)
	ctx := t.Context()
	if ok, err := s.PublishPending(ctx, v); ok || err != nil {
		t.Fatal(ok, err)
	}
	id := publishPlacementTree(t, s)
	retryProjection(t, s, v)
	checkDraftIsolation(t, s, v, id)
}

func retryProjection(t *testing.T, s *SQLStore, v *valkey.Client) {
	t.Helper()
	ctx := t.Context()
	if ok, err := s.PublishPending(ctx, &valkey.Client{}); ok || err == nil {
		t.Fatal("expected failure")
	}
	pending, err := s.ListOutbox(ctx, "pending", 10)
	if err != nil || len(pending) != 4 {
		t.Fatal(pending, err)
	}
	for _, e := range pending {
		if e.FailedAttempts != 1 || e.LastErrorSanitized != "valkey_publish_failed" || e.AggregateVersion != 2 {
			t.Fatal(e)
		}
		if err = s.RetryOutbox(ctx, e.EventID); err != nil {
			t.Fatal(err)
		}
	}
	if ok, publishErr := s.PublishPending(ctx, v); !ok || publishErr != nil {
		t.Fatal(ok, publishErr)
	}
	if rows, listErr := s.ListOutbox(ctx, "pending", 10); listErr != nil || len(rows) != 0 {
		t.Fatal(rows, listErr)
	}
	if err = s.RetryOutbox(ctx, pending[0].EventID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func checkDraftIsolation(t *testing.T, s *SQLStore, v *valkey.Client, id string) {
	t.Helper()
	ctx := t.Context()
	before := readProjection(t, s, v)
	update := PublisherInput{Name: "changed", Status: "paused", Version: 2}
	draft, err := s.UpdatePublisher(ctx, id, update)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.UpdatePublisher(ctx, id, update); !errors.Is(err, ErrVersionConflict) {
		t.Fatal(err)
	}
	if _, err = s.PublishPending(ctx, v); err != nil || readProjection(t, s, v) != before {
		t.Fatal("draft leaked", err)
	}
	if _, err = s.Publish(ctx, AggregatePublisher, id, draft.Version); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PublishPending(ctx, v); err != nil || readProjection(t, s, v)[:20] <= before[:20] {
		t.Fatal("version did not advance", err)
	}
	manifest, err := s.LoadPublishedManifest(ctx)
	if err != nil || manifest.Publishers[id].Status != "paused" || manifest.Publishers[id].Name != "changed" {
		t.Fatal("pause not published", err)
	}
}

func TestRefreshKeepsLastValidProjection(t *testing.T) {
	s, v := publicationStore(t)
	other, _ := publicationStore(t)
	snapshot.Reset()
	t.Cleanup(snapshot.Reset)
	ctx := t.Context()
	id := publishPlacementTree(t, s)
	if _, err := s.PublishPending(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshPublished(ctx); err != nil {
		t.Fatal(err)
	}
	old, version, err := snapshot.Current()
	if err != nil || old.Publishers[id].Name != "original" || version != readProjection(t, s, v)[:20] {
		t.Fatal(version, err)
	}
	loads := snapshot.Loads()
	unchanged := func() {
		t.Helper()
		if current, v, err := snapshot.Current(); err != nil || current != old || v != version || snapshot.Loads() != loads {
			t.Fatalf("unexpected replacement: %q %v", v, err)
		}
	}
	if err := other.RefreshPublished(ctx); !errors.Is(err, ErrNoPublishedConfig) {
		t.Fatal(err)
	}
	unchanged()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.RefreshPublished(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	unchanged()
	// Simulate a partial restore limited to this test tenant.
	if _, err := s.db.ExecContext(ctx, "DELETE FROM ssp_published_config WHERE tenant_id=? AND aggregate_type=?", s.tenantID, AggregatePublisher); err != nil {
		t.Fatal(err)
	}
	if err := s.RefreshPublished(ctx); err == nil || !strings.Contains(err.Error(), "has no publisher") {
		t.Fatal(err)
	}
	unchanged()
}

func TestPublisherLockTenantAndRepublish(t *testing.T) {
	s, v := publicationStore(t)
	other, _ := publicationStore(t)
	ctx := t.Context()
	id := publishPlacementTree(t, s)
	if ok, err := s.PublishPending(ctx, v); err != nil || !ok {
		t.Fatal(ok, err)
	}
	before := readProjection(t, s, v)
	checkForeignPublisher(t, other, id)

	checkLockedPublisher(t, s, id)
	if pending, err := s.ListOutbox(ctx, "pending", 10); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	if readProjection(t, s, v) != before {
		t.Fatal("projection changed during rejected publish")
	}
	checkPublisherReplay(t, s, v, id, before)
}

func checkPublisherReplay(t *testing.T, s *SQLStore, v *valkey.Client, id, before string) {
	t.Helper()
	ctx := t.Context()
	if version, err := s.Publish(ctx, AggregatePublisher, id, 2); err != nil || version != PublishConfigVersion(3) {
		t.Fatal(version, err)
	}
	if _, err := s.Publish(ctx, AggregatePublisher, id, 2); !errors.Is(err, ErrVersionConflict) {
		t.Fatal(err)
	}
	if pending, err := s.ListOutbox(ctx, "pending", 10); err != nil || len(pending) != 1 || pending[0].AggregateID != id || pending[0].AggregateVersion != 3 {
		t.Fatal(pending, err)
	}
	if ok, err := s.PublishPending(ctx, v); err != nil || !ok {
		t.Fatal(ok, err)
	}
	after := readProjection(t, s, v)
	if after[:20] <= before[:20] {
		t.Fatal("manifest did not advance")
	}
	if ok, err := s.PublishPending(ctx, v); err != nil || !ok || readProjection(t, s, v) != after {
		t.Fatal("reconciliation changed published envelope", err)
	}

}

func checkLockedPublisher(t *testing.T, s *SQLStore, id string) {
	t.Helper()
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	var version uint64
	if err := tx.QueryRowContext(ctx, "SELECT version FROM publisher WHERE tenant_id=? AND publisher_id=UNHEX(?) FOR UPDATE", s.tenantID, id).Scan(&version); err != nil || version != 2 {
		t.Fatal(version, err)
	}
	wait, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if _, err := s.Publish(wait, AggregatePublisher, id, 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

}

func checkForeignPublisher(t *testing.T, other *SQLStore, id string) {
	t.Helper()
	ctx := t.Context()
	if _, err := other.Publish(ctx, AggregatePublisher, id, 2); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := other.UpdatePublisher(ctx, id, PublisherInput{Name: "foreign", Version: 2}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if items, err := other.ListPublishers(ctx); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
	if pending, err := other.ListOutbox(ctx, "pending", 10); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}

}
