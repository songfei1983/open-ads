//go:build consentlive && reportlive && draftlive && inventorylive

package control

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/songfei1983/open-ads/dmp/synthetic"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/unlink"
)

func verifyUnlink(t *testing.T, p *workerProbe, plan DeliveryPlan, db *sql.DB, g *synthetic.Attribution, batch []byte) {
	ctx := t.Context()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(batch)
	sink := unlink.Source{DB: p.demand, Tenant: plan.Tenant, Advertiser: plan.Advertiser, Digest: digest, Key: key}
	rejectWrongSource(t, sink)
	if !dispatchUnlink(t, p, db, g, sink, pub) {
		return
	}
	var n int
	if err := g.Unlink(ctx, digest, pub, sink.Exchange); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE action='unlink_order' AND state='confirmed' AND receipt IS NOT NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal("missing confirmation", err)
	}
	if g.Send(ctx, batch) == nil {
		t.Fatal("relinked")
	}
	var own, other int
	err = p.demand.QueryRowContext(ctx, "SELECT SUM(tenant_id=? AND click_ref IS NULL),SUM(tenant_id<>? AND click_ref IS NOT NULL) FROM dsp_conversion WHERE currency='USD' AND gross_micros=6000 AND refunded_micros=(event_version-1)*1000", plan.Tenant[:], plan.Tenant[:]).Scan(&own, &other)
	if err != nil || own != 2 || other != 2 {
		t.Fatal("scope or amounts changed", own, other, err)
	}
	checkRetained(t, p, plan, db)
	t.Log("unlink A=2 B=0 orders retained=4 receipt recovered")
}

func rejectWrongSource(t *testing.T, sink unlink.Source) {
	ctx := t.Context()
	digest := sink.Digest
	target := synthetic.UnlinkTarget(sink.Tenant, sink.Advertiser, digest)
	wrong := sink
	wrong.Digest = [32]byte{}
	if _, err := wrong.Exchange(ctx, "invalid", "invalid", true); err == nil {
		t.Fatal("wrong digest")
	}
	if _, err := wrong.Exchange(ctx, synthetic.UnlinkTarget(wrong.Tenant, wrong.Advertiser, wrong.Digest), "bad", true); err == nil {
		t.Fatal("wrong stored body")
	}
	wrong = sink
	wrong.Key = nil
	if _, err := wrong.Exchange(ctx, target, "bad", true); err == nil {
		t.Fatal("missing signing key")
	}
}
func dispatchUnlink(t *testing.T, p *workerProbe, db *sql.DB, g *synthetic.Attribution, sink unlink.Source, pub ed25519.PublicKey) bool {
	ctx := t.Context()
	digest := sink.Digest
	fail := os.Getenv("LOSE_WITNESS") == "yes"
	if fail {
		if _, err := p.demand.ExecContext(ctx, "CREATE TRIGGER reject_unlink BEFORE UPDATE ON dsp_conversion FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='unlink fault'"); err != nil {
			t.Fatal(err)
		}
	}
	lost := func(ctx context.Context, target, claim string, first bool) ([]byte, error) {
		if !first {
			t.Fatal("missing initial dispatch")
		}
		_, err := sink.Exchange(ctx, target, claim, first)
		if fail {
			if err == nil {
				t.Fatal("fault ignored")
			}
			return nil, err
		}
		if err != nil {
			t.Fatal(err)
		}
		return nil, errors.New("reply lost")
	}
	if err := g.Unlink(ctx, digest, pub, lost); err == nil {
		t.Fatal("lost reply confirmed")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE action='unlink_order' AND state='pending' AND claim_id IS NOT NULL").Scan(&n); err != nil || n != 1 {
		t.Fatal("missing pending unlink", err)
	}
	if fail {
		if _, err := p.demand.ExecContext(ctx, "DROP TRIGGER reject_unlink"); err != nil {
			t.Fatal(err)
		}
		if g.Unlink(ctx, digest, pub, sink.Exchange) == nil {
			t.Fatal("unproven receipt")
		}
		if err := p.demand.QueryRowContext(ctx, "SELECT COUNT(click_ref) FROM dsp_conversion WHERE NOT EXISTS(SELECT 1 FROM unlink_receipt)").Scan(&n); err != nil || n != 4 {
			t.Fatal("rollback failed", err)
		}
		t.Log("unlink rollback links=4 receipts=0 pending")
		return false
	}
	return true
}
