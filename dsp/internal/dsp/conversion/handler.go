// Package conversion accepts advertiser-signed purchase snapshots independently
// of the bidding and settlement paths. Attribution happens after ingestion.
package conversion

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-sql-driver/mysql"
)

const Path = "/advertiser/v1/conversions"

var (
	id       = regexp.MustCompile("^[0-9a-f]{32}$")
	currency = regexp.MustCompile("^[A-Z]{3}$")
	order    = regexp.MustCompile("^[0-9a-f]{64}$")
)

type Purchase struct {
	OrderKey    string    `json:"order_key"`
	Version     uint32    `json:"version"`
	Click       string    `json:"click_ref"`
	PurchasedAt time.Time `json:"purchased_at"`
	Currency    string    `json:"currency"`
	Gross       int64     `json:"gross_micros"`
	Refunded    int64     `json:"refunded_micros"`
}

type Handler struct {
	record             func(context.Context, Purchase) (outcome, error)
	tenant, advertiser string
	secret             []byte
}

// New binds a key to one configured tenant and advertiser, never to request fields.
func New(db *sql.DB, tenant, advertiser, secret string) (*Handler, error) {
	key, err := hex.DecodeString(secret)
	if db == nil || !id.MatchString(tenant) || !id.MatchString(advertiser) || err != nil || len(key) != 32 {
		return nil, errors.New("invalid conversion configuration")
	}
	return &Handler{sqlRecorder{db, tenant, advertiser}.record, tenant, advertiser, key}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	stamp := r.Header.Get("X-OpenAds-Time")
	epoch, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || epoch < now.Unix()-300 || epoch > now.Unix()+300 {
		w.WriteHeader(401)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	mac := hmac.New(sha256.New, h.secret)
	mac.Write([]byte("POST\n" + Path + "\n" + h.tenant + "\n" + h.advertiser + "\n" + stamp + "\n"))
	mac.Write(body)
	sig, err := hex.DecodeString(r.Header.Get("X-OpenAds-Signature"))
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		w.WriteHeader(401)
		return
	}
	p, ok := decodePurchase(body, now)
	if !ok {
		w.WriteHeader(400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	result, err := h.record(ctx, p)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	switch result {
	case accepted:
		w.WriteHeader(http.StatusAccepted)
	case replay:
		w.WriteHeader(http.StatusOK)
	case conflict:
		w.WriteHeader(http.StatusConflict)
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

type outcome uint8

const (
	accepted outcome = iota + 1
	replay
	conflict
)

type sqlRecorder struct {
	db                 *sql.DB
	tenant, advertiser string
}

func (h sqlRecorder) record(ctx context.Context, p Purchase) (outcome, error) {
	// Serialize only versions of the same order. Newer snapshots may arrive first.
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			slog.ErrorContext(ctx, "rollback conversion", "error", err)
		}
	}()

	const scope = "tenant_id=UNHEX(?) AND advertiser_id=UNHEX(?) AND order_key=UNHEX(?)"
	when := p.PurchasedAt.UTC().Format("2006-01-02 15:04:05.000000")
	_, err = tx.ExecContext(ctx, `INSERT INTO dsp_conversion
 (tenant_id,advertiser_id,order_key,event_version,click_ref,purchased_at,currency,gross_micros,refunded_micros,received_at)
 VALUES(UNHEX(?),UNHEX(?),UNHEX(?),?,UNHEX(?),?,?,?,?,UTC_TIMESTAMP(6))`, h.tenant, h.advertiser, p.OrderKey, p.Version, p.Click, when, p.Currency, p.Gross, p.Refunded)
	duplicate, err := classifyInsert(err)
	if err != nil {
		return 0, err
	}
	var conflicts int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_conversion WHERE `+scope+` AND
 (click_ref<>UNHEX(?) OR purchased_at<>? OR currency<>? OR gross_micros<>?
 OR (event_version<=? AND refunded_micros>?) OR (event_version>=? AND refunded_micros<?)) FOR UPDATE`,
		h.tenant, h.advertiser, p.OrderKey, p.Click, when, p.Currency, p.Gross, p.Version, p.Refunded, p.Version, p.Refunded).Scan(&conflicts)
	if err != nil {
		return 0, err
	}
	return finishRecord(duplicate, conflicts, tx.Commit)
}

func classifyInsert(err error) (bool, error) {
	var mysqlErr *mysql.MySQLError
	duplicate := errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
	if err != nil && !duplicate {
		return false, err
	}
	return duplicate, nil
}

// Conflicts take precedence even for an existing order version.
func finishRecord(duplicate bool, conflicts int, commit func() error) (outcome, error) {
	if conflicts != 0 {
		return conflict, nil
	}
	if duplicate {
		return replay, nil
	}
	return accepted, commit()
}

func decodePurchase(body []byte, now time.Time) (Purchase, bool) {
	var p Purchase
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !order.MatchString(p.OrderKey) || !id.MatchString(p.Click) || p.Version == 0 ||
		!currency.MatchString(p.Currency) || p.Gross <= 0 || p.Refunded < 0 || p.Refunded > p.Gross || p.PurchasedAt.UTC().Year() < 2000 || p.PurchasedAt.After(now.Add(5*time.Minute)) || p.PurchasedAt.Nanosecond()%1000 != 0 {
		return Purchase{}, false
	}
	return p, true
}
