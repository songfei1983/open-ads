//go:build frequencylive

package frequency

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var errHot = errors.New("frequency view unavailable")

type hotCache interface {
	Do(context.Context, ...string) (any, error)
}
type hotView struct {
	cache hotCache
	epoch [16]byte
	key   string
}
type hotPermit struct {
	reservationGate
	view hotView
}

// Rebuild only the requested window set. Switching sets invalidates older readers.
// An unacknowledged cache install cannot publish an epoch to the SQL guard.
func rebuildHot(ctx context.Context, db *sql.DB, c hotCache, r Request, now time.Time) (view hotView, failure error) {
	var zero hotView
	p, e := Build(r)
	if e != nil || !validClock(now, p) || c == nil {
		return zero, ErrPlan
	}
	tx, e := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if e != nil {
		return zero, e
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			view = zero
			failure = errors.Join(failure, err)
		}
	}()
	if e = lockGuard(ctx, tx, r, configHash(r)); e != nil {
		return zero, e
	}
	pending, e := expireUnknown(ctx, tx, r, now)
	if e != nil {
		return zero, e
	}
	if pending {
		if e = tx.Commit(); e != nil {
			return zero, e
		}
		return zero, errCapacity
	}
	h := hotView{cache: c}
	rand.Read(h.epoch[:])
	h.key = fmt.Sprintf("frequency:v1:%x", h.epoch)
	result, e := h.execute(ctx, tx, r, p, installHot)
	if e != nil || result != "installed" {
		return zero, errHot
	}
	_, e = tx.ExecContext(ctx, "UPDATE fc_guard SET hot_epoch=? WHERE tenant=? AND subject_ref=?", h.epoch[:], r.Tenant[:], r.Subject[:])
	if e != nil {
		return zero, e
	}
	if e = tx.Commit(); e != nil {
		return zero, e
	}
	return h, nil
}

// Always under the same subject lock as insertPlan. A speculative increment
// without a durable hold causes divergence, never authority to bid.
func (h hotView) check(ctx context.Context, tx *sql.Tx, r Request, p Plan) error {
	var one int
	if tx.QueryRowContext(ctx, "SELECT 1 FROM fc_guard WHERE tenant=? AND subject_ref=? AND hot_epoch=?", r.Tenant[:], r.Subject[:], h.epoch[:]).Scan(&one) != nil {
		return errHot
	}
	result, e := h.execute(ctx, tx, r, p, claimHot)
	if e != nil {
		return errHot
	}
	switch result {
	case "full":
		return errCapacity
	case "held":
		return nil
	default:
		return errHot
	}
}
func (h hotView) execute(ctx context.Context, tx *sql.Tx, r Request, p Plan, script string) (any, error) {
	counts, e := windowUsage(ctx, tx, p)
	if e != nil {
		return nil, e
	}
	args := []string{"EVAL", script, "1", h.key, fmt.Sprintf("%x/%x/%x/%d/%d/%x", h.epoch, r.Tenant, r.Subject, r.Generation, r.PolicyVersion, configHash(r))}
	for _, a := range p.holds {
		k := a.Key
		args = append(args, windowField(k), fmt.Sprint(counts[k].Active), fmt.Sprint(a.Cap))
	}
	result, e := h.cache.Do(ctx, args...)
	if script == claimHot && (result == "held") != p.fits(counts) {
		return nil, errHot
	}
	return result, e
}

const hotRun = `
local run=string.match(redis.call('INFO','server'),'run_id:(%x+)')
if not run then return 'unknown' end
local key=KEYS[1]
`
const installHot = hotRun + `
if redis.call('EXISTS',key)~=0 then return 'unknown' end
redis.call('HSET',key,'run',run,'binding',ARGV[1])
for i=2,#ARGV,3 do redis.call('HSET',key,ARGV[i],ARGV[i+1]) end
redis.call('PEXPIRE',key,60000)
return 'installed'`
const claimHot = hotRun + `
if redis.call('PTTL',key)<=0 or redis.call('HGET',key,'run')~=run
 or redis.call('HGET',key,'binding')~=ARGV[1] then return 'unknown' end
local full=false
for i=2,#ARGV,3 do
 if redis.call('HGET',key,ARGV[i])~=ARGV[i+1] then return 'unknown' end
 if tonumber(ARGV[i+1])>=tonumber(ARGV[i+2]) then full=true end
end
if full then return 'full' end
for i=2,#ARGV,3 do redis.call('HINCRBY',key,ARGV[i],1) end
return 'held'`

func windowField(k Key) string {
	return fmt.Sprintf("%d/%x/%d/%d", k.Level, k.Resource, k.Start.Unix(), k.End.Unix())
}
