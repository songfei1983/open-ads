//go:build draftlive

package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type scopedManifest struct{}
type routeDecision struct{ engine decision.FixtureDecisioner }

func (r routeDecision) Decide(ctx context.Context, req decision.Request) (decision.Response, error) {
	m, ok := ctx.Value(scopedManifest{}).(*snapshot.Manifest)
	if !ok {
		return decision.Response{}, rbac.ErrHidden
	}
	return r.engine.DecideSingle(ctx, req, m)
}

// BidLoss binds a single trusted seat to a local listener. The codec lives
// only for this synthetic run. Winning routes require a separately approved plan.
func (d *SyntheticDelivery) BidLoss(ctx context.Context, media, actor, origin, secret string, cache *valkey.Client) (http.Handler, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || origin != "http://"+u.Host || len(secret) < 32 {
		return nil, rbac.ErrHidden
	}
	p := d.plan
	if _, err := d.Snapshot(ctx, media, actor, p); err != nil {
		return nil, err
	}
	tenant, seat := deliveryID(p.Tenant), deliveryID(p.Seat)
	store, err := lease.NewSQLBudgetStore(d.w.tenants[p.Tenant].store.db, tenant)
	if err != nil {
		return nil, err
	}
	holds, err := d.runtimeBudget(ctx, store, cache)
	if err != nil {
		return nil, err
	}
	var k [32]byte
	rand.Read(k[:])
	codec, err := lease.NewTokenCodec("v1", k[:])
	if err != nil {
		return nil, err
	}
	s := adapter.NewServer(&config.Config{AdminTenantID: tenant, BidTimeout: 25 * time.Millisecond, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: seat, APIKey: secret}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.SetReserver(holds)
	s.SetSettlementStore(store)
	s.SetTokenCodec(codec)
	s.SetDecisioner(routeDecision{decision.FixtureDecisioner{TenantID: tenant, TokenCodec: codec, Reserver: holds, BaseNoticeURL: origin, Whitelist: []domain.WhiteListEntry{{Host: "example.test", MIME: "image/png"}}}})
	s.SetReady(true)
	handler := s.SyntheticBidLoss(deliveryID(p.Line))
	if p.Win {
		handler = s.SyntheticWinner(deliveryID(p.Line))
	}
	return d.guarded(media, actor, handler), nil
}

func (d *SyntheticDelivery) runtimeBudget(ctx context.Context, store *lease.SQLBudgetStore, cache *valkey.Client) (*lease.ValkeyReserver, error) {
	p := d.plan
	owner := deliveryID(p.Seat)
	allocator, err := lease.NewValkeyBudgetAllocator(cache, deliveryID(p.Tenant), owner)
	if err != nil {
		return nil, err
	}
	holds, err := lease.NewValkeyReserver(allocator, time.Minute, 11*time.Minute, time.Second, nil)
	if err != nil {
		return nil, err
	}
	grants, err := store.AllocateRuntimeGrants(ctx, deliveryID(p.Line), owner, deliveryID(p.Event), domain.Micros(p.Limit), time.Now().UTC())
	if err != nil {
		return nil, err
	}
	allow := make([]bool, len(grants))
	for i, g := range grants {
		allow[i], err = store.ClaimRuntimeInstall(ctx, g.LeaseID)
		if err != nil {
			return nil, err
		}
	}
	return holds, holds.InstallRuntimeGrants(ctx, grants, allow)
}

// Read bounded input before locking; flush the response only after both
// fences return. Separate budget and cache writes are not a distributed commit.
func (d *SyntheticDelivery) guarded(media, actor string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
		if err != nil || r.Method == "GET" && len(body) > 0 {
			w.WriteHeader(400)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		out := httptest.NewRecorder()
		_, err = d.resolve(r.Context(), media, actor, "", func(ctx context.Context, m *snapshot.Manifest) {
			next.ServeHTTP(out, r.WithContext(context.WithValue(ctx, scopedManifest{}, m)))
		})
		if err != nil {
			w.WriteHeader(403)
			return
		}
		for k, v := range out.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(out.Code)
		if _, err := w.Write(out.Body.Bytes()); err != nil {
			return
		}
	})
}
