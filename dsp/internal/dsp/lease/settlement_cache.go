package lease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strconv"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

const settlementCacheTimeout = 10 * time.Millisecond
const settlementCacheTTL = "60"

type settlementCacheClient interface {
	Do(context.Context, ...string) (any, error)
}

type settlementCache struct {
	client settlementCacheClient
	prefix string
}

// EnableSettlementCache configures the committed receipt cache before serving.
// All replicas of one database use the same epoch. Rotate it after a restore.
func (s *SQLBudgetStore) EnableSettlementCache(client *valkey.Client, epoch string) {
	digest := sha256.Sum256([]byte(epoch))
	s.settlementCache = settlementCache{
		client: client,
		prefix: "dsp:budget:settlement:{" + hex.EncodeToString(s.tenantID) + "}:" + hex.EncodeToString(digest[:]) + ":",
	}
}

func (c settlementCache) settle(ctx context.Context, params SettlementParams, reservationID []byte, persist func(context.Context, SettlementParams, []byte) error) error {
	key := c.prefix + hex.EncodeToString(reservationID)
	want := string(params.Outcome) + ":" + strconv.FormatInt(int64(params.ActualAmount), 10)

	readCtx, cancelRead := context.WithTimeout(ctx, settlementCacheTimeout)
	value, err := c.client.Do(readCtx, "GET", key)
	cancelRead()
	if stored, ok := value.(string); ctx.Err() == nil && err == nil && ok && stored == want {
		return nil
	}

	if err := persist(ctx, params, reservationID); err != nil {
		return err
	}
	// Only a committed result may suppress a later database transaction.
	writeCtx, cancelWrite := context.WithTimeout(ctx, settlementCacheTimeout)
	defer cancelWrite()
	if _, err := c.client.Do(writeCtx, "SET", key, want, "EX", settlementCacheTTL); err != nil {
		slog.DebugContext(ctx, "could not cache committed settlement", "error", err)
	}
	return nil
}
