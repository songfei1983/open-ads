//go:build draftlive && inventorylive

package control

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/conversion"
)

func verifyOrders(t *testing.T, p *workerProbe, pair [2]deliveryCase, refs [2]string) {
	t.Helper()
	if refs[0] == refs[1] {
		t.Fatal("click collision")
	}
	t.Run("attribution", func(t *testing.T) {
		for i, c := range pair {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				plan := c.d.plan
				var key [32]byte
				rand.Read(key[:])
				h, err := conversion.New(p.demand, deliveryID(plan.Tenant), deliveryID(plan.Advertiser), hex.EncodeToString(key[:]))
				if err != nil {
					t.Fatal(err)
				}
				mux := http.NewServeMux()
				mux.Handle("POST "+conversion.Path, c.d.guarded(c.media, c.actor, h))
				srv := httptest.NewServer(mux)
				defer srv.Close()
				order := conversion.Purchase{OrderKey: strings.Repeat("a", 64), Version: 1, Click: refs[i], PurchasedAt: time.Now().UTC().Truncate(time.Microsecond), Currency: "USD", Gross: int64(100 + i)}
				postOrder(t, srv, pair[1-i].d.plan, key, order, 401)
				postOrder(t, srv, plan, key, order, 202)
				postOrder(t, srv, plan, key, order, 200)
				order.Click = refs[1-i]
				postOrder(t, srv, plan, key, order, 409)
				// Ingestion stores signed snapshots. Only the offline join can award credit.
				order.OrderKey = strings.Repeat("b", 64)
				postOrder(t, srv, plan, key, order, 202)
				verifyRevenue(t, p, plan, refs[i], order.Gross)
			})
		}
	})
}

func postOrder(t *testing.T, srv *httptest.Server, plan DeliveryPlan, key [32]byte, order conversion.Purchase, want int) {
	t.Helper()
	b, err := json.Marshal(order)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+conversion.Path, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte("POST\n" + conversion.Path + "\n" + deliveryID(plan.Tenant) + "\n" + deliveryID(plan.Advertiser) + "\n" + stamp + "\n"))
	mac.Write(b)
	req.Header.Set("X-OpenAds-Time", stamp)
	req.Header.Set("X-OpenAds-Signature", hex.EncodeToString(mac.Sum(nil)))
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(res.Body)
	if res.StatusCode != want {
		t.Fatalf("order status=%d want=%d", res.StatusCode, want)
	}
}

// Execute the performance.sql join at the server boundary without granting
// either service access to the other's database.
func verifyRevenue(t *testing.T, p *workerProbe, plan DeliveryPlan, ref string, want int64) {
	t.Helper()
	var source []byte
	var matched string
	var clicked time.Time
	err := p.supply.QueryRowContext(t.Context(), `SELECT c.impression_key,c.clicked_at,LOWER(HEX(c.click_ref)) FROM ssp_click c JOIN ssp_delivery_event e ON e.tenant_id=c.tenant_id AND e.source_event_key=c.impression_key WHERE e.tenant_id=? AND e.publisher_id=? AND e.placement_id=? AND e.event_type='impression' AND e.creative_id=? AND e.dsp_id=?`, plan.Tenant[:], plan.Publisher[:], plan.Placement[:], plan.Asset[:], plan.Seat[:]).Scan(&source, &clicked, &matched)
	if err != nil {
		t.Fatal(err)
	}
	if matched != ref {
		t.Fatal("foreign click")
	}
	var n, total int64
	err = p.demand.QueryRowContext(t.Context(), `SELECT COUNT(*),COALESCE(SUM(o.gross_micros-o.refunded_micros),0) FROM dsp_conversion o
 JOIN dsp_delivery_event e ON e.tenant_id=o.tenant_id AND e.advertiser_id=o.advertiser_id AND e.currency=o.currency
 JOIN advertiser_spend_ledger s ON s.tenant_id=e.tenant_id AND s.source_event_id=e.event_id AND s.advertiser_id=e.advertiser_id AND s.campaign_id=e.campaign_id AND s.currency=e.currency
 WHERE o.tenant_id=? AND o.advertiser_id=? AND e.campaign_id=? AND e.line_item_id=? AND e.event_type='billable' AND e.source_event_key=? AND s.entry_type='billable'
 AND o.click_ref=UNHEX(?) AND o.purchased_at>=? AND o.purchased_at<DATE_ADD(?,INTERVAL 7 DAY)
 AND o.event_version=(SELECT MAX(v.event_version) FROM dsp_conversion v WHERE v.tenant_id=o.tenant_id AND v.advertiser_id=o.advertiser_id AND v.order_key=o.order_key)`, plan.Tenant[:], plan.Advertiser[:], plan.Campaign[:], plan.Line[:], source, matched, clicked, clicked).Scan(&n, &total)
	if err != nil || n != 1 || total != want {
		t.Fatalf("attributed orders=%d revenue=%d want=%d err=%v", n, total, want, err)
	}
}
