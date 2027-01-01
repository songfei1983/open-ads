//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

var errUnresolved = errors.New("SQL charged, runtime unresolved")

func expectedReplay(x invoice, err error) bool {
	if x.fault != nil {
		return errors.Is(err, errUnresolved)
	}
	return err == nil
}

// Delete only the first authenticated reservation after its SQL commit.
func armLoss(t *testing.T, b *recordingStore) {
	p := b.first.Load()
	x := b.invoices[p.AuctionID]
	v := &valkey.Client{Address: os.Getenv("PAIR_VALKEY"), Password: os.Getenv("PAIR_PASSWORD"), Timeout: time.Second}
	if !strings.HasPrefix(v.Address, "127.0.0.1:") || v.Password == "" {
		t.Fatal("isolated cache required")
	}
	key := fmt.Sprintf("dsp:budget:reservation:{%s}:%x", p.TenantID, sha256.Sum256([]byte(p.ReservationID)))
	var called atomic.Int32
	x.fault = func(ctx context.Context, id string) error {
		if called.Add(1) != 1 || id != p.ReservationID {
			return ErrPlan
		}
		n, e := v.Do(ctx, "DEL", key)
		if e != nil || n != int64(1) {
			return ErrPlan
		}
		return nil
	}
	b.invoices[p.AuctionID] = x
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		n, e := v.Do(ctx, "EXISTS", key)
		if e != nil || n != int64(0) || called.Load() != 1 {
			t.Error("key resurrected or repeated dispatch", n, e)
		}
		if e = v.Close(); e != nil {
			t.Error(e)
		}
	})
}

// Compare the AEAD-bound original demands and leases to the immutable issue.
// No cache write, no new reservation and no positive delivery acknowledgement.
func (x invoice) inspectMissing(ctx context.Context, p lease.SettlementParams, want []lease.Demand) error {
	store, err := lease.NewSQLBudgetStore(x.c.db, p.TenantID)
	if err != nil {
		return err
	}
	r := lease.Reservation{ID: p.ReservationID, Demands: p.Demands, LeaseIDs: p.LeaseIDs}
	f := lease.ChargeFence{Hold: x.f.Hold, Fact: x.f.digest(), Lookup: true, Receipt: receiptHash(attemptKey{reservation: r.ID, hold: x.f.Hold}, r, want)}
	p.OccurredAt = x.f.At
	if err = store.ChargeSynthetic(ctx, p, f); err != nil {
		return errors.New("unverified SQL receipt")
	}
	return errUnresolved
}

func checkMissing(t *testing.T, x invoice, p lease.SettlementParams) {
	ctx := t.Context()
	store, e := lease.NewSQLBudgetStore(x.c.db, p.TenantID)
	if e != nil {
		t.Fatal(e)
	}
	p.OccurredAt = x.f.At
	r := lease.Reservation{ID: p.ReservationID, Demands: p.Demands, LeaseIDs: p.LeaseIDs}
	f := lease.ChargeFence{Hold: x.f.Hold, Fact: x.f.digest(), Receipt: receiptHash(attemptKey{reservation: r.ID, hold: x.f.Hold}, r, p.Demands)}
	if !errors.Is(store.ChargeSynthetic(ctx, p, f), lease.ErrRuntimePending) {
		t.Fatal("stale dispatch")
	}
	f.Lookup = true
	f.Receipt[0] ^= 1
	if !errors.Is(store.ChargeSynthetic(ctx, p, f), lease.ErrInvalidSettlement) {
		t.Fatal("unbound receipt")
	}
}
