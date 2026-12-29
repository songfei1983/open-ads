//go:build inventorylive

package control

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

func TestPublisherSupplyLive(t *testing.T) {
	p := probeInventory(t)
	sessions := map[string]rbac.Session{}
	keys := []string{strings.Repeat("x", 32), strings.Repeat("y", 32)}
	tokens := []string{parentID, policyID}
	ids := []rbac.ID{{15: 3}, {15: 4}}
	for i, id := range ids {
		p.seed(t, id, "same")
		subject := rbac.Principal{Tenant: id, Actor: rbac.ID{4}, Membership: rbac.ID{5}, Organization: rbac.ID(parentKey), Kind: "publisher", Epoch: 1}
		sessions[tokens[i]] = rbac.Session{Subject: subject, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: subject.Organization}}}
		publishSupply(t, p, id, keys[i])
		flushSupply(t, p, id)
	}
	h, err := NewSyntheticInventoryHandler(p.iam, p.supply, p.demand, ids, sessions)
	if err != nil {
		t.Fatal(err)
	}
	p.server = httptest.NewServer(h)
	t.Cleanup(p.server.Close)
	start := func() *httptest.Server {
		handler, err := NewPublisherSupply(p.iam, p.supply, p.demand, sessions, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return srv
	}
	srv := start()
	for i, token := range tokens {
		mediaRequest(t, srv, token, keys[i], keys[i], 400)
		p.request(t, token, "POST", slotPath+parentID+"/placements/"+resourceID+"/publish", 202)
		mediaRequest(t, srv, token, keys[i], keys[i], 503)
		flushSupply(t, p, ids[i])
		mediaRequest(t, srv, token, keys[i], keys[i], 200)
		mediaRequest(t, srv, token, keys[1-i], keys[1-i], 404)
		mediaRequest(t, srv, token, keys[i], keys[1-i], 401)
	}
	t.Run("simultaneous", func(t *testing.T) {
		for i, token := range tokens {
			t.Run(string(rune('A'+i)), func(t *testing.T) {
				t.Parallel()
				mediaRequest(t, srv, token, keys[i], keys[i], 200)
				mediaRequest(t, srv, token, keys[1-i], keys[1-i], 404)
			})
		}
	})
	other := strings.Repeat("z", 32)
	publishOtherSupply(t, p, ids[0], other)
	flushSupply(t, p, ids[0])
	mediaRequest(t, srv, tokens[0], other, other, 404)
	srv.Close()
	srv = start()
	mediaRequest(t, srv, tokens[0], keys[0], keys[0], 200)
	inventorySQL(t, p.iam, "UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", ids[0][:])
	mediaRequest(t, srv, tokens[0], keys[0], keys[0], 404)
	mediaRequest(t, srv, tokens[1], keys[1], keys[1], 200)
	inventorySQL(t, p.iam, "UPDATE tenant SET epoch=2 WHERE tenant_id=?", ids[1][:])
	mediaRequest(t, srv, tokens[1], keys[1], keys[1], 503)
}

func publishSupply(t *testing.T, p *inventoryProbe, id rbac.ID, key string) {
	t.Helper()
	var site string
	if err := p.supply.QueryRowContext(t.Context(), "SELECT LOWER(HEX(property_id)) FROM placement WHERE tenant_id=?", id[:]).Scan(&site); err != nil {
		t.Fatal(err)
	}
	store, err := NewSQLStore(p.supply, hex.EncodeToString(id[:]))
	if err != nil {
		t.Fatal(err)
	}
	createSupply(t, store, site, key)
}

func createSupply(t *testing.T, store *SQLStore, site, key string) {
	t.Helper()
	ep, err := store.CreateSupplyEndpoint(t.Context(), SupplyEndpointInput{PropertyID: site, Name: key[:1] + "-supply", Credential: key, RateLimitPerSecond: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Publish(t.Context(), AggregateSupplyEndpoint, ep.ID, 1); err != nil {
		t.Fatal(err)
	}
}

func publishOtherSupply(t *testing.T, p *inventoryProbe, id rbac.ID, key string) {
	t.Helper()
	store, err := NewSQLStore(p.supply, hex.EncodeToString(id[:]))
	if err != nil {
		t.Fatal(err)
	}
	inventorySQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'other','publisher')", id[:], policyKey)
	inventorySQL(t, p.supply, "INSERT INTO publisher(tenant_id,publisher_id,name,status,version,created_at,updated_at) VALUES (?,?,'other','draft',1,NOW(),NOW())", id[:], policyKey)
	site, err := store.CreateProperty(t.Context(), PropertyInput{PublisherID: policyID, Name: "other", Type: "site", ExternalID: "other.test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range [][2]string{{AggregatePublisher, policyID}, {AggregateProperty, site.ID}} {
		if _, err := store.Publish(t.Context(), obj[0], obj[1], 1); err != nil {
			t.Fatal(err)
		}
	}
	createSupply(t, store, site.ID, key)
}

func mediaRequest(t *testing.T, srv *httptest.Server, token, key, sign string, want int) {
	t.Helper()
	body := `{"id":"same","imp":[{"id":"1","tagid":"` + resourceID + `","banner":{"w":728,"h":90}}],"site":{"domain":"example.test"}}`
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/openrtb2/auction", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Supply-Key", key)
	req.Header.Set("X-Tenant-ID", policyID)
	if err := requestauth.SignRequest(req, []byte(body), []byte(sign), time.Now()); err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	var data struct {
		ID, Code string
		NBR      int
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || resp.StatusCode != want || want == 200 && (data.ID != "same" || data.NBR != 2) {
		t.Fatalf("HTTP %d want %d code=%s nbr=%d err=%v", resp.StatusCode, want, data.Code, data.NBR, err)
	}
}

func flushSupply(t *testing.T, p *inventoryProbe, id rbac.ID) {
	t.Helper()
	addr := os.Getenv("SUPPLY_VALKEY_ADDR")
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatal("isolated Valkey required")
	}
	store, err := NewSQLStore(p.supply, hex.EncodeToString(id[:]))
	if err != nil {
		t.Fatal(err)
	}
	client := &valkey.Client{Address: addr, Password: os.Getenv("RBAC_LIVE_PASSWORD"), Timeout: time.Second}
	if ok, err := store.PublishPending(t.Context(), client); err != nil || !ok {
		t.Fatalf("publish: %v %v", ok, err)
	}
}
