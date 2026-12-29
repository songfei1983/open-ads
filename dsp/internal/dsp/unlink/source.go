//go:build consentlive && reportlive

// Package unlink serves the closed synthetic two-version order fixture only.
package unlink

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/songfei1983/open-ads/dmp/synthetic"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/conversion"
)

type Source struct {
	DB                 *sql.DB
	Tenant, Advertiser [16]byte
	Digest             [32]byte
	Key                ed25519.PrivateKey
}

const whereOrder = "tenant_id=? AND advertiser_id=? AND order_key=UNHEX(?)"

var errInvalid = errors.New("unverified synthetic order")

func (s Source) Exchange(ctx context.Context, target, claim string, first bool) (receipt []byte, resultErr error) {
	if target != synthetic.UnlinkTarget(s.Tenant, s.Advertiser, s.Digest) || claim == "" {
		return nil, errInvalid
	}
	order := strings.Repeat("b", 64)
	if !first {
		var proof []byte
		err := s.DB.QueryRowContext(ctx, "SELECT proof FROM unlink_receipt WHERE "+whereOrder+" AND target=? AND claim=?", s.Tenant[:], s.Advertiser[:], order, target, claim).Scan(&proof)
		return proof, err
	}
	if len(s.Key) != ed25519.PrivateKeySize {
		return nil, errInvalid
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			resultErr = errors.Join(resultErr, e)
		}
	}()
	if err := s.validate(ctx, tx, order); err != nil {
		return nil, err
	}
	proof := ed25519.Sign(s.Key, []byte("deleted/v1/"+target+"/"+claim))
	_, err = tx.ExecContext(ctx, "INSERT INTO unlink_receipt VALUES(?,?,UNHEX(?),?,?,?)", s.Tenant[:], s.Advertiser[:], order, target, claim, proof)
	if err != nil {
		return nil, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE dsp_conversion SET click_ref=NULL WHERE "+whereOrder, s.Tenant[:], s.Advertiser[:], order)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 2 {
		return nil, errInvalid
	}
	return proof, tx.Commit()
}

func (s Source) validate(ctx context.Context, tx *sql.Tx, order string) error {
	var batch [2]conversion.Purchase
	for i := range batch {
		o := &batch[i]
		o.OrderKey = order
		o.Version = uint32(i + 1)
		err := tx.QueryRowContext(ctx, "SELECT LOWER(HEX(click_ref)),purchased_at,currency,gross_micros,refunded_micros FROM dsp_conversion WHERE "+whereOrder+" AND event_version=? FOR UPDATE", s.Tenant[:], s.Advertiser[:], order, o.Version).Scan(&o.Click, &o.PurchasedAt, &o.Currency, &o.Gross, &o.Refunded)
		if err != nil {
			return err
		}
		o.PurchasedAt = o.PurchasedAt.UTC()
	}
	body, err := json.Marshal(batch)
	if err != nil || sha256.Sum256(body) != s.Digest {
		return errInvalid
	}
	return nil
}
