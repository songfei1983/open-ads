//go:build qualitylive

package quality

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/songfei1983/open-ads/identity/rbac"
)

// TicketHandler is mounted only by an isolated synthetic TLS server.
// Receipt lookup uses POST to keep the command and evidence out of the URL.
func TicketHandler(access *rbac.CampaignAccess) http.Handler {
	mux := http.NewServeMux()
	for _, path := range []string{"actions", "receipt"} {
		mux.HandleFunc("POST /admin/v2/quality/tickets/{id}/"+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || len(r.Header.Values("Authorization")) != 1 {
				w.WriteHeader(401)
				return
			}
			id := ticketRef(r.PathValue("id"))
			c, ok := ticketCommand(w, r)
			if !ok || id == (Ref{}) {
				w.WriteHeader(400)
				return
			}
			call := ApplyTicket
			if path == "receipt" {
				call = LookupTicketReceipt
			}
			v, err := call(r.Context(), access, token, id, c)
			switch {
			case errors.Is(err, rbac.ErrUnauthenticated):
				w.WriteHeader(401)
			case errors.Is(err, rbac.ErrHidden):
				w.WriteHeader(404)
			case errors.Is(err, rbac.ErrCommitUnknown):
				w.Header().Set("Ticket-Recovery", "lookup-only")
				w.WriteHeader(503)
			case err != nil:
				w.WriteHeader(503)
			default:
				w.Header().Set("Content-Type", "application/json")
				if _, err := fmt.Fprintf(w, `{"version":%d}`, v); err != nil {
					return
				}
			}
		})
	}
	return mux
}

func ticketRef(s string) (id Ref) {
	if len(s) != 32 {
		return Ref{}
	}
	if _, err := hex.Decode(id[:], []byte(s)); err != nil {
		return Ref{}
	}
	return id
}

func ticketCommand(w http.ResponseWriter, r *http.Request) (Transition, bool) {
	var c Transition
	if r.URL.RawQuery != "" || len(r.Header.Values("Idempotency-Key")) != 1 || r.Header.Get("Content-Type") != "application/json" {
		return c, false
	}
	c.Key = ticketRef(r.Header.Get("Idempotency-Key"))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return c, false
	}
	var action, evidence string
	fields := map[any]any{"action": &action, "result": &c.Result, "version": &c.Version, "evidence": &evidence}
	for d.More() {
		key, err := d.Token()
		if err != nil || fields[key] == nil || d.Decode(fields[key]) != nil {
			return c, false
		}
		delete(fields, key)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return c, false
	}
	c.Evidence = ticketRef(evidence)
	c.To = map[string]Stage{"decide": Decided, "appeal": Appealed, "close": Closed}[action]
	_, err := d.Token()
	return c, len(fields) == 0 && errors.Is(err, io.EOF) && c.valid() && c.Version+1 == uint64(c.To)
}
