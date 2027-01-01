//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

const seat = "dsp-02000000000000000000000000000000"

type batchRoutes map[string]decision.SyntheticBanner

func (b batchRoutes) Decide(ctx context.Context, r decision.Request) (decision.Response, error) {
	route, ok := b[r.ID]
	if !ok {
		return decision.Response{RequestID: r.ID, NoBid: true}, nil
	}
	return route.Decide(ctx, r)
}

func pinnedBanner(t *testing.T, c *coordinator, q Request, v permit, codec *lease.TokenCodec, hash [32]byte) decision.SyntheticBanner {
	line, campaign := fmt.Sprintf("%x", c.dedicatedLine), fmt.Sprintf("%x", q.Limits[1].Resource)
	var price int64
	if err := c.db.QueryRowContext(t.Context(), "SELECT bid_cpm_micros FROM line_item WHERE tenant_id=? AND line_item_id=? AND campaign_id=? AND status='active' AND currency='USD'", q.Tenant[:], c.dedicatedLine[:], q.Limits[1].Resource[:]).Scan(&price); err != nil || price != 7000 {
		t.Fatal("line price", price, err)
	}
	m := &snapshot.Manifest{Version: line, Campaigns: map[string]domain.Campaign{campaign: {ID: campaign, Active: true, LineItemIDs: []string{line}}},
		LineItems: map[string]domain.LineItem{line: {ID: line, CampaignID: campaign, Active: true, Currency: "USD", BidCPMMicros: price, BannerWidth: 300, BannerHeight: 250, CreativeIDs: []string{"018f7a3b2c9d7e1fa3b4c5d6e7f89008"}}},
		Creatives: map[string]domain.Creative{"018f7a3b2c9d7e1fa3b4c5d6e7f89008": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89008", Active: true, AssetMeta: domain.AssetMeta{Host: "asset.test", MIMEType: "image/png", SizeKB: 1, AssetRef: "synthetic", Hash: "synthetic", Width: 300, Height: 250}}}}
	if e := snapshot.Register(m); e != nil {
		t.Fatal(e)
	}
	f := decision.FixtureDecisioner{ManifestVersion: line, Whitelist: []domain.WhiteListEntry{{Host: "asset.test", MIME: "image/png"}}, TenantID: fmt.Sprintf("%x", q.Tenant), TokenCodec: codec, BaseNoticeURL: "http://127.0.0.1:8081"}
	return decision.SyntheticBanner{Auction: fmt.Sprintf("%x", q.Auction), Fixture: f, Bid: fmt.Sprintf("%x", q.Bid.Bid), Imp: fmt.Sprintf("%x", q.Imp), Line: line, Issue: func(ctx context.Context, want []lease.Demand) (lease.Reservation, error) {
		return c.issue(ctx, q, v, hash, want)
	}}
}

func competeTwenty(t *testing.T, pairs [20]*coordinator, req [20]Request, v [20]permit) map[string]registration {
	key := rand.Text() + rand.Text()
	codec := billingCodec(t)
	var e error
	routes := batchRoutes{}
	var bodies [20][]byte
	var hashes [20][32]byte
	db := supplyDB(t)
	var plans [20]synthetic.FrequencyAuction
	for i, q := range req {
		plans[i] = supplyPlan(t, q, pairs[i], codec)
		bodies[i], e = plans[i].Wire()
		if e != nil {
			t.Fatal(e)
		}
		hashes[i] = sha256.Sum256(bodies[i])
		routes[fmt.Sprintf("%x", q.Auction)] = pinnedBanner(t, pairs[i], q, v[i], codec, hashes[i])
	}
	obs := new(observations)
	selected, report, pngHash := selectBatch(t, pairs, req, routes)
	prepareBatch(t, selected, &plans, pngHash, bodies[0], key, pairs[0], req[0])
	srv := newBidServer(selected, hashes[:], key, obs)
	defer srv.Close()
	send := func(body []byte, secret string, replay http.Header) wireBid {
		return sendSigned(t, srv, body, secret, replay)
	}
	rejectMalformed(t, send, bodies[0], key)
	results := runAuctions(t, db, plans, key, srv.URL, obs)
	var elapsed, handler [20]time.Duration
	var bids int
	for range req {
		res := <-results
		i := res.index
		elapsed[i], handler[i] = res.elapsed, res.handler
		if res.status != 200 || res.ID != fmt.Sprintf("%x", req[i].Auction) {
			t.Fatal("response", res.status, i)
		}
		if len(res.SeatBid) == 0 {
			if res.NBR == 0 || res.BidID != "" {
				t.Fatal("invalid no bid")
			}
			continue
		}
		bids++
		checkBid(t, res, pairs[i], req[i], hashes[i], codec)
		if send(bodies[i], key, res.header).status != 401 {
			t.Fatal("nonce replay")
		}
		retry := send(bodies[i], key, nil)
		if retry.status != 200 || len(retry.SeatBid) != 0 || retry.NBR == 0 {
			t.Fatal("fresh nonce reissue")
		}
	}
	checkUnavailable(t, *pairs[0], req[0], v[0], routes, bodies[0], key)
	if bids != 3 {
		t.Fatal("bid count", bids)
	}
	if report != nil {
		report(elapsed[:], handler[:], hashes)
	}
	return obs.pins
}

type wireBid struct {
	elapsed, handler time.Duration
	index, status    int
	header           http.Header
	ID, BidID, Cur   string
	NBR              int
	SeatBid          []struct {
		Seat string
		Bid  []struct {
			ID, ImpID, AdID, ADM string
			Price                float64
			Ext                  struct {
				Reservation string `json:"reservation_id"`
				Token       string `json:"reservation_ref"`
			}
		}
	}
}

func sendSigned(t *testing.T, srv *httptest.Server, body []byte, key string, headers http.Header) (out wireBid) {
	r, e := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/openrtb2/bid", bytes.NewReader(body))
	if e != nil {
		return
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(requestauth.HeaderSeatID, seat)
	if headers != nil {
		r.Header = headers.Clone()
	} else if requestauth.SignRequest(r, body, []byte(key), time.Now()) != nil {
		return
	}
	out.header = r.Header.Clone()
	resp, e := srv.Client().Do(r)
	if e != nil {
		return
	}
	out.status = resp.StatusCode
	if out.status == 200 && json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&out) != nil {
		out.status = 0
	}
	if resp.Body.Close() != nil {
		out.status = 0
	}
	return
}

func checkBid(t *testing.T, r wireBid, c *coordinator, q Request, hash [32]byte, codec *lease.TokenCodec) {
	checkSeat(t, r)
	bid := r.SeatBid[0].Bid[0]
	id, e := preparedID(t.Context(), c.db, q, 7)
	if e != nil || bid.ID != fmt.Sprintf("%x", q.Bid.Bid) || r.BidID != bid.ID || bid.ImpID != fmt.Sprintf("%x", q.Imp) || bid.AdID != fmt.Sprintf("%x", c.dedicatedLine) || bid.Price != 0.007 || r.Cur != "USD" || bid.ADM == "" || bid.Ext.Reservation != id {
		t.Fatal("bid mismatch")
	}
	checkClaims(t, codec, r, id, c)
	var one int
	if e = c.db.QueryRowContext(t.Context(), "SELECT 1 FROM fc_issue WHERE tenant=? AND opportunity=? AND bid=? AND reservation=? AND request_hash=?", q.Tenant[:], q.Opportunity[:], q.Bid.Bid[:], id, hash[:]).Scan(&one); e != nil {
		t.Fatal(e)
	}
}

func rejectMalformed(t *testing.T, send func([]byte, string, http.Header) wireBid, body []byte, key string) {
	if send(body, "wrong", nil).status != 401 || send(bytes.Replace(body, []byte(`"id":"05`), []byte(`"id":"06`), 1), key, nil).status != 400 {
		t.Fatal("unsigned or wrong imp")
	}
}

func checkClaims(t *testing.T, codec *lease.TokenCodec, r wireBid, id string, c *coordinator) {
	bid := r.SeatBid[0].Bid[0]
	claims, e := codec.Open(bid.Ext.Token, time.Now())
	if e != nil || claims.BidID != bid.ID || claims.AuctionID != r.ID || claims.ImpressionID != bid.ImpID || claims.ReservationID != id || claims.ReservedMicros != 7 || claims.LineItemID != bid.AdID || claims.TenantID != fmt.Sprintf("%x", c.tenant) {
		t.Fatal("token mismatch")
	}
}

func checkSeat(t *testing.T, r wireBid) {
	if len(r.SeatBid) != 1 || r.SeatBid[0].Seat != seat || len(r.SeatBid[0].Bid) != 1 {
		t.Fatal("seat")
	}
}

func newBidServer(routes decision.Decisioner, hashes [][32]byte, key string, obs *observations) *httptest.Server {
	s := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: 5 * time.Second, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: seat, APIKey: key}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.PinFrequencyRequests(hashes)
	s.SetDecisioner(routes)
	return httptest.NewServer(obs.wrap(s.Handler()))
}

// Restart the seat adapter without its nonce cache. An unavailable authority
// or a misrouted pinned opportunity must never yield an observed bid.
func checkUnavailable(t *testing.T, c coordinator, q Request, v permit, routes batchRoutes, body []byte, key string) {
	id := fmt.Sprintf("%x", q.Auction)
	hash := sha256.Sum256(body)
	offline := bridgeDB(t)
	if err := offline.Close(); err != nil {
		t.Fatal(err)
	}
	c.db = offline
	route := routes[id]
	route.Issue = func(ctx context.Context, want []lease.Demand) (lease.Reservation, error) {
		return c.issue(ctx, q, v, hash, want)
	}
	for _, auction := range []string{id, "wrong"} {
		route.Auction = auction
		srv := newBidServer(batchRoutes{id: route}, [][32]byte{hash}, key, new(observations))
		res := sendSigned(t, srv, body, key, nil)
		srv.Close()
		if res.status != 200 || res.NBR == 0 || len(res.SeatBid) != 0 {
			t.Fatal("unavailable or wrong auction")
		}
	}
}

func billingCodec(t *testing.T) *lease.TokenCodec {
	var key [32]byte
	if _, e := io.ReadFull(os.Stdin, key[:]); e != nil {
		t.Fatal(e)
	}
	codec, e := lease.NewTokenCodec("test", key[:])
	if e != nil {
		t.Fatal(e)
	}
	return codec
}

func prepareBatch(t *testing.T, selected decision.Decisioner, plans *[20]synthetic.FrequencyAuction, pngHash [32]byte, body []byte, key string, c *coordinator, q Request) {
	t.Helper()
	for i := range plans {
		plans[i].PublishedPNG = pngHash
	}
	if g, ok := selected.(interface {
		rejectContexts(*testing.T, []byte, string, string)
	}); ok {
		g.rejectContexts(t, body, plans[0].Auction, key)
		countRows(t, c.db, q, 0, 0)
	}
}
