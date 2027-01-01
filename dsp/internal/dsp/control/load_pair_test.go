//go:build targetinglive && loadpair

package control

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/loadcheck"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
	"github.com/songfei1983/open-ads/identity/requestauth"
)

const loadSecret = "seat-a-secret-0123456789abcdefghijklmnopqrstuvwxyz"

func loadManifest(t *testing.T) (*SQLStore, *approvedPreview) {
	s, h, line := previewDraft(t)
	items := make([]LineItem, 1, 30)
	items[0] = line
	for range 29 {
		x := line
		x.ID = ""
		x.Version = 0
		adminCall(t, h, "POST", "line-items", x, 201, &x)
		items = append(items, x)
	}
	for _, x := range items {
		publishDraft(t, h, "line-items/"+x.ID, 1, 202)
	}
	rules := make([]previewRule, 0, len(items))
	for group := range slices.Chunk(items, 3) {
		rules = append(rules, slateRules(t, s, group)...)
	}
	p, e := s.approveSlate(t.Context(), rules)
	if e != nil {
		t.Fatal(e)
	}
	readyPreview(t, s, p)
	return s, p
}

type loadSlot struct {
	req      *http.Request
	reply    chan decision.PreviewResult
	expected string
}

func loadRequest(t *testing.T, url string, i int, key tg.Edition) (loadSlot, adapter.ContextGrant) {
	id := tg.ID{byte(i >> 8), byte(i)}
	currency, country := "USD", "USA"
	if i%4 == 0 {
		currency = "EUR"
	}
	if i%4 == 1 {
		country = ""
	}
	body := fmt.Sprintf(`{"id":"%x","cur":["%s"],"imp":[{"id":"1","banner":{"w":300,"h":250}}],"device":{"devicetype":4,"os":"iOS","osv":"17.1","language":"en","carrier":"test-a","geo":{"country":"%s","region":"CA"}}}`, id, currency, country)
	req, e := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/openrtb2/bid", strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set(requestauth.HeaderSeatID, "a")
	now := time.Now().UTC()
	if e = requestauth.SignRequest(req, []byte(body), []byte(loadSecret), now); e != nil {
		t.Fatal(e)
	}
	g := adapter.ContextGrant{Edition: key, Opportunity: id, Digest: sha256.Sum256([]byte(body)), Seat: "a", From: now.Add(-time.Minute), Until: now.Add(time.Minute), Fields: "carrier,country,device,language,os,region,version"}
	return loadSlot{req, make(chan decision.PreviewResult, 1), fmt.Sprintf(`{"id":"%x","nbr":2}`, id)}, g
}

// Route using pre-signed nonces only. The real handler independently verifies
// signatures, digest, replay, scope and current publication twice.
func loadEndpoint(t *testing.T, s *SQLStore, p *approvedPreview, book *decision.PreviewBook, base, n int) (*httptest.Server, []loadSlot) {
	var handlers sync.Map
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, _ := handlers.Load(r.Header.Get(requestauth.HeaderNonce))
		if handler == nil {
			w.WriteHeader(403)
			return
		}
		handler.(http.Handler).ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	srv := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: time.Second, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "a", APIKey: loadSecret}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	slots := make([]loadSlot, n)
	for i := range slots {
		slot, g := loadRequest(t, ts.URL, base+i, p.key)
		slots[i] = slot
		handlers.Store(slot.req.Header.Get(requestauth.HeaderNonce), srv.AuditPreview(p.key, book, func() *adapter.ContextGrant {
			if !s.previewCurrent(t.Context(), p) {
				return nil
			}
			return &g
		}, func(_ decision.Request, _ tg.Query, _ tg.Snapshot, x decision.PreviewResult) { slot.reply <- x }))
	}
	return ts, slots
}

func (s loadSlot) run(client *http.Client) (decision.PreviewResult, error) {
	var zero decision.PreviewResult
	resp, e := client.Do(s.req)
	if e != nil {
		return zero, e
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.Body.Close() != nil || e != nil || resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || strings.TrimSpace(string(data)) != s.expected {
		return zero, fmt.Errorf("unexpected response %d", resp.StatusCode)
	}
	select {
	case x := <-s.reply:
		return x, nil
	default:
		return zero, fmt.Errorf("missing audit")
	}
}

func measurePreview(t *testing.T, s *SQLStore, p *approvedPreview, scan bool, base int) []decision.PreviewResult {
	const n = 200
	book := p.book
	if scan {
		book = book.ScanReference()
	}
	ts, slots := loadEndpoint(t, s, p, book, base, n+8)
	defer ts.Close()
	client := ts.Client()
	client.Timeout = 3 * time.Second
	for _, slot := range slots[n:] {
		if _, e := slot.run(client); e != nil {
			t.Fatal(e)
		}
	}
	results := make([]decision.PreviewResult, n)
	errs := make([]error, n)
	timing := loadcheck.Run(n, func(i int) { results[i], errs[i] = slots[i].run(client) })
	durations := make([]time.Duration, n)
	recalled, eligible, empty := 0, 0, 0
	for i, x := range results {
		want := []int{0, 10, 20, 20}[(base+i)%4]
		if errs[i] != nil || !x.Winner.NoBid || len(x.IDs) != want || x.Winner.Candidate != (want > 0) || scan && x.Recalled != 30 {
			t.Fatalf("slot %d: %v count=%d", i, errs[i], len(x.IDs))
		}
		durations[i] = x.MatchElapsed
		recalled += x.Recalled
		eligible += len(x.IDs)
		if len(x.IDs) == 0 {
			empty++
		}
	}
	t.Logf("preview scan=%t base=%d sent=%d valid=%d failures=0 recalled=%d eligible=%d empty=%d match_us=%s http_us=%s scheduled_us=%s wall=%v", scan, base, n, n, recalled, eligible, empty, loadcheck.Summary(durations), loadcheck.Summary(timing.Service), loadcheck.Summary(timing.Elapsed), timing.Wall)
	return results
}

func TestPreviewLoadPair(t *testing.T) {
	s, p := loadManifest(t)
	for i, scan := range []bool{true, false} {
		base := 1000 * (i + 1)
		first := measurePreview(t, s, p, scan, base)
		second := measurePreview(t, s, p, !scan, base)
		for j, x := range first {
			y := second[j]
			if !slices.Equal(x.IDs, y.IDs) || x.Winner.CandidateLineItemID != y.Winner.CandidateLineItemID {
				t.Fatal("ranking drift", i, j)
			}
		}
	}
}
