//go:build frequencylive && consentlive && frequencybridge && budgetpair && targetinglive && loadpair

package frequency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/control"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

func pairOK(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func publishInventory(t *testing.T, c *coordinator, q Request) (*control.SQLStore, [32]byte) {
	ctx := t.Context()
	s, e := control.NewSQLStore(c.db, fmt.Sprintf("%x", q.Tenant))
	pairOK(t, e)
	fs, e := assets.NewFileStore(t.TempDir())
	pairOK(t, e)
	t.Cleanup(func() { pairOK(t, fs.Close()) })
	s.SetAssetStore(fs)
	var buf bytes.Buffer
	pairOK(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 300, 250))))
	digest := sha256.Sum256(buf.Bytes())
	meta, e := s.UploadAsset(ctx, &buf, "")
	pairOK(t, e)
	ad, e := s.CreateCreative(ctx, control.CreativeInput{ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89008", Status: "active", AssetRef: meta.AssetRef, LandingURL: "https://ads.example.test/landing"})
	pairOK(t, e)
	_, e = s.Publish(ctx, "creative", ad.ID, 1)
	pairOK(t, e)
	_, e = s.Publish(ctx, "campaign", fmt.Sprintf("%x", q.Limits[1].Resource), 1)
	pairOK(t, e)
	execLive(t, c.db, "INSERT INTO line_item_creative(tenant_id,line_item_id,creative_id) SELECT tenant_id,line_item_id,UNHEX(?) FROM line_item WHERE tenant_id=?", ad.ID, q.Tenant[:])
	execLive(t, c.db, `INSERT INTO line_item_targeting_version(tenant_id,line_item_id,targeting_version,targeting_spec,created_at) SELECT tenant_id,line_item_id,targeting_version,'{"banner_sizes":[{"w":300,"h":250}]}',NOW() FROM line_item WHERE tenant_id=?`, q.Tenant[:])
	return s, digest
}

// A trusted contextual fixture, independent of subject, receipt and bid fields.
func contextValues(i int) map[string]string {
	return map[string]string{"device": []string{"mobile", "tablet"}[i%2], "language": []string{"en", "ja", "zh"}[i/2%3], "carrier": []string{"test-a", "test-b"}[i/6%2], "os": []string{"ios", "android"}[i/12]}
}

func publishRules(t *testing.T, s *control.SQLStore, pairs [20]*coordinator) map[string][]byte {
	extensions := map[string][]byte{}
	for i, c := range pairs {
		id := fmt.Sprintf("%x", c.dedicatedLine)
		_, e := s.Publish(t.Context(), "line_item", id, 1)
		pairOK(t, e)
		rule := map[string]any{"version": 1}
		for k, v := range contextValues(i) {
			rule["include."+k] = []string{v}
		}
		extensions[id], e = json.Marshal(rule)
		pairOK(t, e)
	}
	return extensions
}

// The issuer may only see the exact selected published row, never a fallback.
func bindLine(t *testing.T, m *snapshot.Manifest, b decision.SyntheticBanner) decision.SyntheticBanner {
	line := m.LineItems[b.Line]
	campaign := m.Campaigns[line.CampaignID]
	if line.ID != b.Line || line.BidCPMMicros != 7000 || len(line.CreativeIDs) != 1 {
		t.Fatal("published row")
	}
	campaign.LineItemIDs = []string{line.ID}
	version := "bound-" + line.ID
	pairOK(t, snapshot.Register(&snapshot.Manifest{Version: version, Campaigns: map[string]domain.Campaign{campaign.ID: campaign}, LineItems: map[string]domain.LineItem{line.ID: line}, Creatives: m.Creatives}))
	b.Fixture.ManifestVersion = version
	b.Fixture.Whitelist = []domain.WhiteListEntry{{Host: "ads.example.test", MIME: "image/png"}}
	return b
}

type boundSlate struct {
	book    *decision.PreviewBook
	key     tg.Edition
	current func(context.Context) bool
	grants  map[string]tg.Snapshot
	routes  batchRoutes
	samples sync.Map
}

func (a *boundSlate) Decide(ctx context.Context, r decision.Request) (decision.Response, error) {
	deny := decision.Response{RequestID: r.ID, NoBid: true}
	grant, ok := a.grants[r.ID]
	if !ok || !a.current(ctx) {
		return deny, nil
	}
	q := tg.Query{Edition: a.key, Opportunity: grant.Opportunity, At: time.Now().UTC()}
	src := tg.Source{Authorize: func(x tg.Query, fields []string) bool {
		return x == q && grant.Tenant == x.Tenant && !x.At.Before(grant.From) && x.At.Before(grant.Until) && slices.Equal(fields, []string{"carrier", "device", "language", "os"})
	}, Read: func(tg.Query, []string) (tg.Edition, tg.Snapshot) { return a.key, grant }}
	result, e := a.book.Preview(ctx, r, q, src)
	b := a.routes[r.ID]
	if e != nil || len(result.IDs) != 1 || !result.Winner.Candidate || result.Winner.CandidateLineItemID != b.Line || result.IDs[0] != b.Line || !a.current(ctx) {
		return deny, nil
	}
	a.samples.LoadOrStore(r.ID, result)
	return b.Decide(ctx, r)
}

func selectBatch(t *testing.T, pairs [20]*coordinator, req [20]Request, routes batchRoutes) (decision.Decisioner, func([]time.Duration, []time.Duration, [20][32]byte), [32]byte) {
	arm := os.Getenv("PAIR_TARGET")
	if arm != "scan" && arm != "index" {
		t.Fatal("expected paired mode")
	}
	s, digest := publishInventory(t, pairs[0], req[0])
	rules := publishRules(t, s, pairs)
	key, book, current, e := s.PairSlate(t.Context(), rules)
	pairOK(t, e)
	rejectDrift(t, s, rules)
	if arm == "scan" {
		book = book.ScanReference()
	}
	m, e := s.LoadPublishedManifest(t.Context())
	pairOK(t, e)
	a := &boundSlate{book: book, key: key, current: current, grants: map[string]tg.Snapshot{}, routes: routes}
	for i, q := range req {
		id := fmt.Sprintf("%x", q.Auction)
		if q.Opportunity != q.Auction || key.Tenant != tg.ID(q.Tenant) {
			t.Fatal("grant scope")
		}
		routes[id] = bindLine(t, m, routes[id])
		a.grants[id] = tg.Snapshot{Tenant: key.Tenant, Opportunity: tg.ID(q.Opportunity), Source: "synthetic", From: q.Earliest.Add(-time.Minute), Until: q.Earliest, Values: contextValues(i)}
	}
	return a, func(times, handler []time.Duration, hashes [20][32]byte) { a.report(t, times, handler, hashes) }, digest
}

func (a *boundSlate) report(t *testing.T, times, handler []time.Duration, hashes [20][32]byte) {
	pct := func(v []time.Duration) [3]int64 {
		slices.Sort(v)
		return [3]int64{int64(v[9]), int64(v[18]), int64(v[19])}
	}
	var matches [20]time.Duration
	var stats struct {
		Match, Handler, Auction [3]int64
		Set                     [16]byte
		Recalled, Eligible      int
	}
	for id, g := range a.grants {
		v, ok := a.samples.Load(id)
		if !ok {
			t.Fatal("missing selection")
		}
		x := v.(decision.PreviewResult)
		matches[g.Opportunity[0]-1] = x.MatchElapsed
		stats.Eligible += len(x.IDs)
		stats.Recalled += x.Recalled
	}
	raw, e := json.Marshal(hashes)
	pairOK(t, e)
	digest := sha256.Sum256(raw)
	copy(stats.Set[:], digest[:16])
	stats.Handler = pct(handler)
	stats.Match = pct(matches[:])
	stats.Auction = pct(times)
	data, e := json.Marshal(stats)
	pairOK(t, e)
	pairOK(t, os.WriteFile(filepath.Join(os.Getenv("PROOF_DIR"), "timing.json"), data, 0600))
}

// An incomplete edition or second activation must never replace the approved book.
func rejectDrift(t *testing.T, s *control.SQLStore, rules map[string][]byte) {
	t.Helper()
	for _, bad := range []map[string][]byte{nil, {"invalid": nil}, rules} {
		if _, _, _, err := s.PairSlate(t.Context(), bad); err == nil {
			t.Fatal("invalid or duplicate activation")
		}
	}
}

// Authenticate real pinned bytes with a missing, wrong or expired contextual
// grant. The original grants are restored before starting concurrent traffic.
func (a *boundSlate) rejectContexts(t *testing.T, body []byte, id, key string) {
	t.Helper()
	good := a.grants[id]
	badTenant, expired, switched := good, good, good
	badTenant.Tenant[0]++
	expired.Until = time.Now().Add(-time.Second)
	switched.Values = contextValues(1)
	for _, bad := range []tg.Snapshot{{}, badTenant, expired, switched} {
		a.grants[id] = bad
		srv := newBidServer(a, [][32]byte{sha256.Sum256(body)}, key, new(observations))
		res := sendSigned(t, srv, body, key, nil)
		srv.Close()
		if res.status != 200 || res.NBR == 0 || len(res.SeatBid) != 0 {
			t.Fatal("invalid contextual grant admitted")
		}
	}
	a.grants[id] = good
}
