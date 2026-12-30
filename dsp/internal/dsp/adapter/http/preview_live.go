//go:build targetinglive

package http

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

// ContextGrant is trusted synthetic configuration for one exact signed banner.
// It is not identity consent and is never decoded from the wire.
type ContextGrant struct {
	tg.Edition
	Opportunity  tg.ID
	Digest       [32]byte
	Seat, Fields string
	From, Until  time.Time
}

const previewFields = "carrier,country,device,language,os,region,version"

func (g *ContextGrant) valid(key tg.Edition, seat string, body []byte, now time.Time) bool {
	return g != nil && g.Edition == key && g.Seat == seat && g.Fields == previewFields && g.Opportunity != (tg.ID{}) && !g.From.IsZero() && !now.Before(g.From) && now.Before(g.Until) && sha256.Sum256(body) == g.Digest
}

// TargetPreview constructs an isolated handler, never mounted on Server.Handler.
// It reuses seat authorization, replay fencing and decision input conversion.
// No result other than a no-bid is disclosed to a seat.
func (s *Server) TargetPreview(key tg.Edition, book *decision.PreviewBook, current func() *ContextGrant, observe func(bool)) http.Handler {
	return s.AuditPreview(key, book, current, func(_ decision.Request, _ tg.Query, _ tg.Snapshot, result decision.PreviewResult) {
		if observe != nil {
			observe(result.Winner.Candidate)
		}
	})
}

// PreviewAudit runs locally after the second grant check; never serialize inputs.
type PreviewAudit func(decision.Request, tg.Query, tg.Snapshot, decision.PreviewResult)

func (s *Server) AuditPreview(key tg.Edition, book *decision.PreviewBook, current func() *ContextGrant, observe PreviewAudit) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /openrtb2/bid", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil || r.URL.RawQuery != "" {
			w.WriteHeader(400)
			return
		}
		seat, ok := s.authenticateInboundSeat(w, r, body)
		if !ok {
			return
		}
		now := time.Now().UTC()
		if current == nil || book == nil {
			w.WriteHeader(403)
			return
		}
		issued := current()
		if !issued.valid(key, seat, body, now) {
			w.WriteHeader(403)
			return
		}
		g := *issued
		var req openRTBRequest
		if json.Unmarshal(body, &req) != nil || len(req.Imp) != 1 {
			w.WriteHeader(400)
			return
		}
		if req.ID != hex.EncodeToString(g.Opportunity[:]) {
			w.WriteHeader(403)
			return
		}
		input, ok := req.decisionInput(w, "")
		if !ok {
			return
		}
		q := tg.Query{Edition: key, Opportunity: g.Opportunity, At: now}
		result, signals, valid := preview(r, book, input, q, &g, body)
		if !valid {
			w.WriteHeader(400)
			return
		}
		if !g.stillCurrent(current()) {
			w.WriteHeader(403)
			return
		}
		if observe != nil {
			observe(input, q, signals, result)
		}
		writeJSON(w, 200, map[string]any{"id": input.ID, "nbr": 2})
	})
	return mux
}

type previewEnvelope struct {
	ID  string   `json:"id"`
	Cur []string `json:"cur,omitempty"`
	Imp []struct {
		ID     string `json:"id"`
		Banner struct {
			W int `json:"w"`
			H int `json:"h"`
		} `json:"banner"`
	} `json:"imp"`
	Device struct {
		Type     int    `json:"devicetype"`
		OS       string `json:"os"`
		Version  string `json:"osv"`
		Language string `json:"language"`
		Carrier  string `json:"carrier"`
		Geo      struct {
			Country string `json:"country"`
			Region  string `json:"region"`
		} `json:"geo"`
	} `json:"device"`
}

// Canonical reconstruction rejects duplicate/extra fields at every depth.
// The synthetic seat has one fixed, fully authorized coarse projection.
func (g ContextGrant) parse(body []byte) (tg.Snapshot, bool) {
	var e previewEnvelope
	if json.Unmarshal(body, &e) != nil || len(e.Imp) != 1 || e.Imp[0].ID != "1" {
		return tg.Snapshot{}, false
	}
	canonical, err := json.Marshal(e)
	if err != nil || !bytes.Equal(body, canonical) {
		return tg.Snapshot{}, false
	}
	d := e.Device
	country := map[string]string{"USA": "US", "JPN": "JP"}[d.Geo.Country]
	device := map[int]string{2: "desktop", 4: "mobile", 5: "tablet"}[d.Type]
	os := map[string]string{"iOS": "ios", "Android": "android", "Linux": "linux"}[d.OS]
	values := map[string]string{"country": country, "region": country + "-" + d.Geo.Region, "device": device, "os": os, "version": os + "/" + d.Version, "language": d.Language, "carrier": d.Carrier}
	return tg.Snapshot{Source: "synthetic", Tenant: g.Tenant, Opportunity: g.Opportunity, From: g.From, Until: g.Until, Values: values}, true
}

func preview(r *http.Request, book *decision.PreviewBook, input decision.Request, q tg.Query, g *ContextGrant, body []byte) (decision.PreviewResult, tg.Snapshot, bool) {
	key := q.Edition
	var allowed, valid bool
	var signals tg.Snapshot
	src := tg.Source{
		Authorize: func(_ tg.Query, fields []string) bool {
			allowed = strings.Join(fields, ",") == g.Fields
			return allowed
		},
		Read: func(_ tg.Query, _ []string) (tg.Edition, tg.Snapshot) {
			signals, valid = g.parse(body)
			return key, signals
		},
	}
	result, err := book.Preview(r.Context(), input, q, src)
	return result, signals, err == nil && allowed && valid
}

func (g ContextGrant) stillCurrent(latest *ContextGrant) bool {
	return latest != nil && *latest == g && time.Now().UTC().Before(g.Until)
}
