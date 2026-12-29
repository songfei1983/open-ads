//go:build measurementlive

package http_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/measurementtest"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/identity/schain"
	adapterHTTP "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

const permitted = `{"ver":"1.0","complete":1,"nodes":[{"asi":"a.test","sid":"one","hp":1},{"asi":"b.test","sid":"two","hp":0}]}`

func TestSingleImpHTTP(t *testing.T) {
	key := strings.Repeat("k", 32)
	logs := new(bytes.Buffer)
	logger := slog.New(slog.NewTextHandler(logs, nil))
	received := make(chan schain.Report, 16)
	bidder := measurementtest.Bidder(logger, key, permitted, func(r schain.Report) { received <- r })
	statuses := make(chan int, 16)
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bidder.ServeHTTP(observedResponse{w, statuses}, r)
	}))
	t.Cleanup(dsp.Close)
	digest := sha256Hex([]byte("synthetic"))
	activateTestManifest(t, dsp.URL, snapshot.Creative{ID: testCreative, AssetRef: "as:" + testTenant + ":" + digest, AssetSHA256: digest, Width: 728, Height: 90, MIMEType: "image/png", LandingURLHost: "publisher.test", LandingURL: "https://publisher.test/landing", Status: snapshot.StatusActive, Version: 1})
	cfg := &config.Config{ServiceName: "ssp", AuctionTimeout: 150 * time.Millisecond, DSPTimeout: 100 * time.Millisecond, AllowPrivateCallbacks: true, RequireSupplySignature: true, RequestSignatureTTL: time.Minute, DSPBidSigningSecret: key}
	for _, tc := range []struct {
		name, chain, allow, want string
		code                     int
	}{
		{"valid", strings.Replace(permitted, "a.test", "A.TEST", 1), permitted, permitted, 200},
		{"optional", strings.Replace(permitted, `"hp":1`, `"hp":1,"rid":"secret"`, 1), permitted, permitted, 200},
		{"absent", "", permitted, "", 200},
		{"forbidden", permitted, "", "", 200},
		{"unlisted", strings.Replace(permitted, "one", "secret", 1), permitted, "", 200},
		{"wrong-type", strings.Replace(permitted, `"hp":1`, `"hp":true`, 1), permitted, "", 400},
		{"wrong", strings.Replace(permitted, "1.0", "1.1", 1), permitted, "", 400},
		{"loop", strings.ReplaceAll(strings.ReplaceAll(permitted, "b.test", "A.test"), "two", "one"), permitted, "", 400},
		{"limit", strings.Replace(permitted, "one", strings.Repeat("x", 65), 1), permitted, "", 400},
		{"no contract", permitted, permitted, "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			supply := testSupply
			if tc.code == 403 {
				supply = "other"
			}
			srv := adapterHTTP.NewServer(cfg, logger)
			ts := httptest.NewServer(srv.SyntheticContext(supply, testDSP, dsp.URL+"/openrtb2/bid", tc.allow))
			defer ts.Close()
			raw := strings.TrimSuffix(signedSupplyBody, "}") + `,"user":{"id":"secret","ext":{"consent":"secret"}},"device":{"ip":"192.0.2.1"},"regs":{"gpp":"secret"},"ext":{"email":"secret@example.test","phone":"secret"}`
			if tc.chain != "" {
				raw += `,"source":{"tid":"secret","schain":` + tc.chain + `}`
			}
			req := signedSupplyRequest(t, &harness{ts: ts}, raw+"}")
			checkStatus(t, req, tc.code)
			verifyReceipt(t, received, statuses, tc.code, tc.want)
		})
	}
	checkDirect(t, dsp.URL, key)
	dsp.Close()
	if strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), "192.0.2.1") {
		t.Fatal("log leak")
	}
}

func checkStatus(t *testing.T, req *http.Request, want int) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != want {
		t.Fatalf("status %d error %v", resp.StatusCode, err)
	}
}
func verifyReceipt(t *testing.T, received chan schain.Report, statuses chan int, code int, want string) {
	t.Helper()
	if code != 200 {
		if len(statuses) != 0 || len(received) != 0 {
			t.Fatal("rejected supply escaped")
		}
		return
	}
	if len(statuses) != 1 || <-statuses != 200 || len(received) != 1 {
		t.Fatal("expected one authenticated successful DSP request")
	}
	r := <-received
	b, e := json.Marshal(r.Chain)
	if want == "" {
		want = "null"
	}
	if e != nil || r.Trust != "unknown" || r.Origin != "source.schain" || string(b) != want {
		t.Fatal("unexpected DSP payload")
	}
}
func checkDirect(t *testing.T, url, key string) {
	t.Helper()
	body := `{"id":"0123456789abcdef0123456789abcdef","imp":[{"banner":{"h":90,"w":728},"id":"1"}],"user":{"id":"secret"}}`
	for _, status := range []int{401, 400} {
		req := testRequest(t, http.MethodPost, url+"/openrtb2/bid", strings.NewReader(body))
		req.Header.Set(requestauth.HeaderSeatID, "synthetic")
		if status == 400 {
			if err := requestauth.SignRequest(req, []byte(body), []byte(key), time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		checkStatus(t, req, status)
	}
}

type observedResponse struct {
	http.ResponseWriter
	statuses chan int
}

func (w observedResponse) WriteHeader(code int) {
	w.statuses <- code
	w.ResponseWriter.WriteHeader(code)
}
