//go:build consentlive && reportlive && projectionlive && financeprojection

package synthetic

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/application/consent"
	"github.com/songfei1983/open-ads/identity/watermark"
	"github.com/songfei1983/open-ads/identity/watermark/cohort"
)

// PairedBinding pins the only approved synthetic output and both revisions.
// A later click needs a different grant even when the window is still ready.
func PairedBinding(m cohort.Manifest) [32]byte {
	return aggregateKey(m, []byte("0.5\t0.002\t2.5\n"))
}
func aggregateKey(m cohort.Manifest, body []byte) [32]byte {
	key := m.Binding()
	h := sha256.New()
	h.Write([]byte("local-analytics/paired/v1/USD/7d/ssp-3-3/dsp-3-2/ctr-cpc-roas\x00"))
	h.Write(key[:])
	h.Write(body)
	return [32]byte(h.Sum(nil))
}

// PreparePaired is internal only. The HTTP admission endpoint never dispatches.
func (g *Attribution) PreparePaired(ctx context.Context, s cohort.Sources) (func(context.Context) error, error) {
	m := s.Manifest
	pin := m.Pin(3, 3)
	binding := PairedBinding(m)
	if g.scope.Purpose != "measurement" || g.scope.Recipient != "local-analytics" || g.scope.Tenant != pin.Supply.Tenant || g.scope.RequestBinding != fmt.Sprintf("metrics/v1/USD/7d/order/%x/%x", m.Advertiser, m.Campaign) {
		return nil, consent.ErrDenied
	}
	if _, err := g.Prepare(ctx, binding[:]); err != nil {
		return nil, err
	}
	cut, state := s.Snapshot(ctx, pin)
	w := watermark.Window{Cut: cut, Click: m.Click, AsOf: pin.Supply.End, SupplyThrough: pin.Supply.End, DemandThrough: pin.Demand.End}
	if state != watermark.Confirmed || w.Check(cut, true) != watermark.Ready {
		return nil, consent.ErrDenied
	}
	body, err := aggregate(ctx, s)
	if err != nil || aggregateKey(m, body) != binding || s.Check(ctx, pin) != watermark.Confirmed {
		return nil, consent.ErrDenied
	}
	send, err := g.a.PreparePairedReport(ctx, g.bound(binding[:]), func() error {
		if s.Check(ctx, pin) != watermark.Confirmed {
			return consent.ErrPending
		}
		return g.deliver(append([]byte(nil), body...))
	})
	if err != nil {
		return nil, err
	}
	return func(dispatch context.Context) error {
		if s.Check(dispatch, pin) != watermark.Confirmed {
			return consent.ErrDenied
		}
		return send(dispatch)
	}, nil
}

func aggregate(ctx context.Context, s cohort.Sources) ([]byte, error) {
	m := s.Manifest
	var imps, clicks, cost, net int64
	var ref []byte
	err := s.Supply.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(c.click_ref),MAX(c.click_ref)
 FROM ssp_delivery_event i LEFT JOIN ssp_click c ON c.tenant_id=i.tenant_id AND c.impression_key=i.source_event_key AND c.clicked_at=?
 WHERE i.tenant_id=? AND i.publisher_id=? AND i.placement_id=? AND i.dsp_id=? AND i.creative_id=? AND i.occurred_at=? AND i.event_type='impression' AND i.currency='USD' AND i.schema_version=1`,
		m.Click, m.Tenant[:], m.Publisher[:], m.Placement[:], m.Seat[:], m.Creative[:], m.Start).Scan(&imps, &clicks, &ref)
	if err != nil || imps != 2 || clicks != 1 || len(ref) != 16 {
		return nil, consent.ErrDenied
	}
	err = s.Demand.QueryRowContext(ctx, `SELECT (SELECT SUM(l.amount_micros) FROM advertiser_spend_ledger l JOIN dsp_delivery_event e ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id WHERE l.tenant_id=? AND l.advertiser_id=? AND l.campaign_id=? AND e.line_item_id=? AND l.currency='USD' AND l.entry_type='billable'),
 gross_micros-refunded_micros FROM dsp_conversion WHERE tenant_id=? AND advertiser_id=? AND click_ref=? AND purchased_at=? AND currency='USD' AND order_key=UNHEX(REPEAT('b',64)) AND event_version=3`,
		m.Tenant[:], m.Advertiser[:], m.Campaign[:], m.Line[:], m.Tenant[:], m.Advertiser[:], ref, m.Click).Scan(&cost, &net)
	if err != nil || cost != 2000 || net != 5000 {
		return nil, consent.ErrDenied
	}
	return fmt.Appendf(nil, "%g\t%g\t%g\n", float64(clicks)/float64(imps), float64(cost)/1e6/float64(clicks), float64(net)/float64(cost)), nil
}

// PairedReceipt pins the independent GET channel at synthetic assembly time.
func (g *Attribution) PairedReceipt(m cohort.Manifest, port int, server *x509.Certificate, client tls.Certificate) (string, func(context.Context) error, error) {
	if g.scope.Tenant != m.Pin(3, 3).Supply.Tenant || g.scope.RequestBinding != fmt.Sprintf("metrics/v1/USD/7d/order/%x/%x", m.Advertiser, m.Campaign) {
		return "", nil, consent.ErrDenied
	}
	binding := PairedBinding(m)
	return g.a.MeasurementReceipt(g.bound(binding[:]), port, server, client)
}

// GrantPaired pins the grant to the synthetic paired receiver, independent
// of the legacy metrics table. No caller-provided ticket or row key.
func (g *Attribution) GrantPaired(ctx context.Context, m cohort.Manifest) error {
	if g.scope.Tenant != m.Pin(3, 3).Supply.Tenant || g.scope.RequestBinding != fmt.Sprintf("metrics/v1/USD/7d/order/%x/%x", m.Advertiser, m.Campaign) {
		return consent.ErrDenied
	}
	binding := PairedBinding(m)
	return g.a.GrantPairedMeasurement(ctx, g.bound(binding[:]))
}
