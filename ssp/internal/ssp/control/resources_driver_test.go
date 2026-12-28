package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// Match both the generated key on insert and the subsequent lookup.
type insertedKey struct{ key []byte }

func (k *insertedKey) Match(v driver.Value) bool {
	b, ok := v.([]byte)
	if !ok || len(b) != 16 {
		return false
	}
	if k.key == nil {
		k.key = bytes.Clone(b)
	}
	return bytes.Equal(b, k.key)
}

type draftSQL struct {
	table               string
	insert, update, row []driver.Value
}

func checkDraft[I, R any](t *testing.T, spec draftSQL, input I,
	create func(*SQLStore, context.Context, I) (R, error),
	update func(*SQLStore, context.Context, string, I) (R, error),
	list func(*SQLStore, context.Context) ([]R, error), want R) {
	t.Helper()
	t.Run(spec.table, func(t *testing.T) {
		s, m := driverStore(t)
		ctx := t.Context()
		checkInsert(t, s, m, spec, input, create, update)
		read := "FROM " + spec.table + " WHERE tenant_id = "
		change := "UPDATE " + spec.table + " SET .* WHERE tenant_id = .* AND version = "
		bindings := append([]driver.Value{}, spec.update...)
		bindings = append(bindings, tenantKey, resourceKey, 2)
		m.ExpectExec(change).WithArgs(bindings...).WillReturnError(errDriver)
		if _, err := update(s, ctx, resourceID, input); !errors.Is(err, errDriver) {
			t.Fatal(err)
		}
		for _, failure := range []error{ErrVersionConflict, ErrNotFound, errDriver} {
			m.ExpectExec(change).WithArgs(bindings...).WillReturnResult(sqlmock.NewResult(0, 0))
			q := m.ExpectQuery("SELECT 1 "+read).WithArgs(tenantKey, resourceKey)
			switch {
			case errors.Is(failure, ErrVersionConflict):
				q.WillReturnRows(dataRow(1))
			case errors.Is(failure, ErrNotFound):
				q.WillReturnRows(sqlmock.NewRows([]string{"one"}))
			default:
				q.WillReturnError(failure)
			}
			if _, err := update(s, ctx, resourceID, input); !errors.Is(err, failure) {
				t.Fatalf("miss: got %v want %v", err, failure)
			}
		}
		for _, missing := range []bool{true, false} {
			m.ExpectExec(change).WithArgs(bindings...).WillReturnResult(sqlmock.NewResult(0, 1))
			q := m.ExpectQuery(read).WithArgs(tenantKey, resourceKey)
			if missing {
				q.WillReturnRows(sqlmock.NewRows([]string{"id"}))
			} else {
				q.WillReturnRows(dataRow(spec.row...))
			}
			got, err := update(s, ctx, resourceID, input)
			if missing {
				if !errors.Is(err, ErrNotFound) {
					t.Fatal(err)
				}
			} else if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("updated %+v want %+v: %v", got, want, err)
			}
		}
		m.ExpectQuery(read + ".* ORDER BY").WithArgs(tenantKey).WillReturnRows(dataRow(spec.row...)).RowsWillBeClosed()
		items, err := list(s, ctx)
		if err != nil || !reflect.DeepEqual(items, []R{want}) {
			t.Fatalf("list %+v: %v", items, err)
		}
		m.ExpectQuery(read).WithArgs(tenantKey).WillReturnRows(dataRow("truncated")).RowsWillBeClosed()
		if _, err := list(s, ctx); err == nil {
			t.Fatal("accepted incomplete row")
		}
	})
}

func TestResourceStorage(t *testing.T) {
	type values = []driver.Value
	checkDraft(t, draftSQL{"publisher", values{"pub"}, values{"pub", "paused"}, values{resourceKey, "pub", "paused", 3, 1}},
		PublisherInput{Name: " pub ", Status: "paused", Version: 2}, (*SQLStore).CreatePublisher, (*SQLStore).UpdatePublisher, (*SQLStore).ListPublishers,
		Publisher{ID: resourceID, Name: "pub", Status: "paused", Version: 3, PublishedVersion: 1})
	checkDraft(t, draftSQL{"property", values{parentKey, "web", "site", "site.test"}, values{parentKey, "web", "site", "site.test", "active"}, values{resourceKey, parentKey, "web", "site", "site.test", "active", 3, 1}},
		PropertyInput{PublisherID: parentID, Name: "web", Type: "site", ExternalID: "site.test", Version: 2}, (*SQLStore).CreateProperty, (*SQLStore).UpdateProperty, (*SQLStore).ListProperties,
		Property{ID: resourceID, PublisherID: parentID, Name: "web", Type: "site", ExternalID: "site.test", Status: "active", Version: 3, PublishedVersion: 1})
	const tie = "dsp_priority_then_ssp_hash"
	policy := values{"first", 1, tie, "strict", "exact_match"}
	checkDraft(t, draftSQL{"auction_policy", policy, policy, values{resourceKey, "first", 1, tie, "strict", "exact_match", "active", 3, 1}},
		AuctionPolicyInput{Name: "first", Version: 2}, (*SQLStore).CreateAuctionPolicy, (*SQLStore).UpdateAuctionPolicy, (*SQLStore).ListAuctionPolicies,
		AuctionPolicy{ID: resourceID, Name: "first", At: 1, TieBreaker: tie, FloorEnforcement: "strict", CurrencyPolicy: "exact_match", Status: "active", Version: 3, PublishedVersion: 1})
	origins := []byte(`["https://site.test"]`)
	slot := values{parentKey, policyKey, "slot", "banner", 320, 50, 200, "USD", "consent_required", origins}
	checkDraft(t, draftSQL{"placement", slot, append(append(values{}, slot...), "active"), values{resourceKey, parentKey, policyKey, "slot", "banner", 320, 50, 200, "USD", "consent_required", origins, "active", 3, 1}},
		PlacementInput{PropertyID: parentID, AuctionPolicyID: policyID, Name: "slot", Width: 320, Height: 50, FloorCPMMicros: 200, Currency: "usd", AllowedOrigins: []string{"https://site.test"}, Version: 2}, (*SQLStore).CreatePlacement, (*SQLStore).UpdatePlacement, (*SQLStore).ListPlacements,
		Placement{ID: resourceID, PropertyID: parentID, AuctionPolicyID: policyID, Name: "slot", MediaType: "banner", Width: 320, Height: 50, FloorCPMMicros: 200, Currency: "USD", PrivacyPolicy: "consent_required", AllowedOrigins: []string{"https://site.test"}, Status: "active", Version: 3, PublishedVersion: 1})
	secret := strings.Repeat("x", 32)
	hash := sha256.Sum256([]byte(secret))
	const profile = "openrtb2.6"
	supply := values{parentKey, "supply", profile, hash[:], origins, 8}
	checkDraft(t, draftSQL{"supply_endpoint", supply, append(append(values{}, supply...), "active"), values{resourceKey, parentKey, "supply", profile, hash[:], origins, 8, "active", 3, 1}},
		SupplyEndpointInput{PropertyID: parentID, Name: "supply", Credential: secret, AllowedOrigins: []string{"https://site.test"}, RateLimitPerSecond: 8, Version: 2}, (*SQLStore).CreateSupplyEndpoint, (*SQLStore).UpdateSupplyEndpoint, (*SQLStore).ListSupplyEndpoints,
		SupplyEndpoint{ID: resourceID, PropertyID: parentID, Name: "supply", ProtocolVersion: profile, CredentialConfigured: true, AllowedOrigins: []string{"https://site.test"}, RateLimitPerSecond: 8, Status: "active", Version: 3, PublishedVersion: 1})
	const url = "https://bid.test/bid"
	hosts, cidrs := []byte(`["bid.test"]`), []byte(`["192.0.2.0/24"]`)
	checkDraft(t, draftSQL{"dsp_endpoint", values{"bid", url, profile, hosts, []byte(secret), 1, 25, 10, 3, cidrs}, values{"bid", url, profile, hosts, 1, 25, 10, 3, cidrs, "active", []byte(secret)}, values{resourceKey, "bid", url, profile, hosts, 1, 1, 25, 10, 3, cidrs, "active", 3, 1}},
		DSPEndpointInput{Name: "bid", BidURL: url, CallbackHosts: []string{"bid.test"}, SigningSecret: secret, Priority: 1, TimeoutMS: 25, QPSLimit: 10, PartnerQPSLimit: 3, PartnerAllowedCIDRs: []string{"192.0.2.0/24"}, Status: "active", Version: 2}, (*SQLStore).CreateDSPEndpoint, (*SQLStore).UpdateDSPEndpoint, (*SQLStore).ListDSPEndpoints,
		DSPEndpoint{ID: resourceID, Name: "bid", BidURL: url, OpenRTBProfile: profile, CallbackHosts: []string{"bid.test"}, SigningSecretConfigured: true, Priority: 1, TimeoutMS: 25, QPSLimit: 10, PartnerQPSLimit: 3, PartnerAllowedCIDRs: []string{"192.0.2.0/24"}, Status: "active", Version: 3, PublishedVersion: 1})
}

func checkInsert[I, R any](t *testing.T, s *SQLStore, m sqlmock.Sqlmock, spec draftSQL, input I, create func(*SQLStore, context.Context, I) (R, error), update func(*SQLStore, context.Context, string, I) (R, error)) {
	t.Helper()
	ctx := t.Context()
	var invalid I
	var api *apiError
	if _, err := create(s, ctx, invalid); !errors.As(err, &api) {
		t.Fatalf("invalid draft: %v", err)
	}
	if _, err := update(s, ctx, resourceID, invalid); !errors.As(err, &api) {
		t.Fatalf("invalid change: %v", err)
	}
	if _, err := update(s, ctx, "bad", input); err == nil {
		t.Fatal("accepted malformed ID")
	}
	key := new(insertedKey)
	args := append([]driver.Value{tenantKey, key}, spec.insert...)
	insert := "INSERT INTO " + spec.table + " .*'draft', 1, 0"
	m.ExpectExec(insert).WithArgs(args...).WillReturnError(errDriver)
	if _, err := create(s, ctx, input); !errors.Is(err, errDriver) {
		t.Fatal(err)
	}
	args[1] = new(insertedKey)
	m.ExpectExec(insert).WithArgs(args...).WillReturnResult(sqlmock.NewResult(1, 1))
	read := "FROM " + spec.table + " WHERE tenant_id = "
	m.ExpectQuery(read).WithArgs(tenantKey, args[1]).WillReturnError(errDriver)
	if _, err := create(s, ctx, input); !errors.Is(err, errDriver) {
		t.Fatalf("insert readback: %v", err)
	}

}
