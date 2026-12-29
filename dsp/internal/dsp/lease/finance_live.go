//go:build draftlive

package lease

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/identity/rbac"
)

// Synthetic finance is a dedicated local listener. Never mount it on v1.
type financeHandler struct {
	fence     *rbac.Fence
	decisions *rbac.Decisions
	demand    *sql.DB
}

type adjustment struct {
	Decision string        `json:"decision"`
	Entry    string        `json:"entry"`
	Version  uint64        `json:"version"`
	Amount   domain.Micros `json:"amount_micros"`
}

func NewSyntheticFinance(iam, supply, demand *sql.DB, sessions map[string]rbac.Session) (http.Handler, error) {
	f, err := rbac.NewFence(iam, supply, demand)
	if err != nil {
		return nil, err
	}
	d, err := rbac.NewSyntheticDecisions(iam, sessions)
	if err != nil {
		return nil, err
	}
	h := financeHandler{f, d, demand}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /synthetic/v2/reversals/{action}", h.serve)
	return mux, nil
}

func (h financeHandler) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		w.WriteHeader(401)
		return
	}
	var in adjustment
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Version != 1 || in.Amount <= 0 {
		w.WriteHeader(400)
		return
	}
	var receipt string
	ctx := r.Context()
	err := h.fence.WithFinance(ctx, h.decisions, token, func(tx *sql.Tx, p rbac.Principal) error {
		s, err := NewSQLBudgetStore(h.demand, hex.EncodeToString(p.Tenant[:]))
		if err != nil {
			return err
		}
		receipt, err = s.decideSpend(ctx, tx, h.decisions, p, token, r.PathValue("action"), in)
		return err
	})
	writeFinance(w, receipt, err)
}

func writeFinance(w http.ResponseWriter, id string, err error) {
	switch {
	case errors.Is(err, rbac.ErrUnauthenticated):
		w.WriteHeader(401)
	case errors.Is(err, rbac.ErrHidden), errors.Is(err, sql.ErrNoRows):
		w.WriteHeader(404)
	case errors.Is(err, rbac.ErrCommitUnknown):
		w.Header().Set("X-Reconcile", "status")
		w.WriteHeader(503)
	case err != nil:
		w.WriteHeader(503)
	case id == "":
		w.WriteHeader(202)
	default:
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]string{"entry": id}); err != nil {
			return
		}
	}
}

func (in adjustment) bind(ctx context.Context, tx *sql.Tx, p rbac.Principal) (rbac.Decision, []byte, error) {
	var d rbac.Decision
	id, err := hex.DecodeString(in.Decision)
	if err != nil || len(id) != 16 || hex.EncodeToString(id) != in.Decision {
		return d, nil, rbac.ErrHidden
	}
	original, err := hex.DecodeString(in.Entry)
	if err != nil || len(original) != 16 || hex.EncodeToString(original) != in.Entry {
		return d, nil, rbac.ErrHidden
	}
	var currency string
	var amount domain.Micros
	var source []byte
	err = tx.QueryRowContext(ctx, `SELECT currency,amount_micros,source_event_id FROM advertiser_spend_ledger
 WHERE tenant_id=? AND advertiser_id=? AND entry_id=? AND entry_type='billable' FOR UPDATE`, p.Tenant[:], p.Organization[:], original).Scan(&currency, &amount, &source)
	if err != nil {
		return d, nil, err
	}
	if amount < in.Amount || len(source) != 16 {
		return d, nil, rbac.ErrHidden
	}
	d.ID, d.Organization, d.Version = rbac.ID(id), p.Organization, in.Version
	d.Digest = sha256.Sum256([]byte(fmt.Sprintf("synthetic-reversal/v1/%x/%x/%s/%s/%x/%d/%s/%d/%d", p.Tenant[:], p.Organization[:], in.Decision, in.Entry, source, amount, currency, in.Version, in.Amount)))
	return d, original, nil
}

func (s *SQLBudgetStore) decideSpend(ctx context.Context, tx *sql.Tx, d *rbac.Decisions, p rbac.Principal, token, action string, in adjustment) (string, error) {
	decision, original, err := in.bind(ctx, tx, p)
	if err != nil {
		return "", err
	}
	reason := "synthetic-reversal/" + hex.EncodeToString(decision.Digest[:])
	key := sha256.Sum256([]byte("synthetic-reversal/v1/" + in.Decision))
	switch action {
	case "request":
		return "", d.Propose(ctx, token, decision)
	case "status":
		id, err := s.findReversal(ctx, tx, key, original, in.Amount, reason, true)
		if err == nil && id == "" {
			return "", rbac.ErrHidden
		}
		return id, err
	case "approve":
		if err := d.Approve(ctx, token, decision); err != nil {
			return "", err
		}
		id, _, err := s.reverseInTx(ctx, tx, original, key, in.Amount, reason, hex.EncodeToString(p.Actor[:]), in.Decision, true)
		return id, err
	default:
		return "", rbac.ErrHidden
	}
}
