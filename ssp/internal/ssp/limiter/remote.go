package limiter

import (
	"context"
	"strconv"
)

// remoteCaller is the small slice of a Valkey client the limiter needs.
type remoteCaller interface {
	Do(ctx context.Context, args ...string) (any, error)
}

// sharedBucketScript is an atomic token bucket keyed by KEYS[1] and refilled at
// ARGV[1] tokens per second. Valkey's own TIME is used so SSP replicas do not
// need synchronized clocks. Tokens are capped at the one-second burst size.
const sharedBucketScript = `
local rate = tonumber(ARGV[1])
if rate == nil or rate <= 0 then return 1 end
local now_value = redis.call('TIME')
local now_ms = tonumber(now_value[1]) * 1000 + math.floor(tonumber(now_value[2]) / 1000)
local state = redis.call('HMGET', KEYS[1], 'tokens', 'ts')
local tokens = tonumber(state[1])
local ts = tonumber(state[2])
if tokens == nil or ts == nil then
  tokens = rate
  ts = now_ms
end
local elapsed = now_ms - ts
if elapsed < 0 then elapsed = 0 end
tokens = math.min(rate, tokens + elapsed * rate / 1000)
local allowed = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
end
redis.call('HSET', KEYS[1], 'tokens', string.format('%.6f', tokens), 'ts', tostring(now_ms))
redis.call('PEXPIRE', KEYS[1], 3600000)
return allowed
`

// SetRemote makes subsequent AllowContext calls share the bucket through the
// supplied Valkey-like client. A nil caller restores the in-process behavior.
func (l *Limiter) SetRemote(caller interface {
	Do(ctx context.Context, args ...string) (any, error)
}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if caller == nil {
		l.remote = nil
		return
	}
	l.remote = caller
}

// AllowContext consumes one token using the shared Valkey bucket when one is
// configured. It falls back to the local bucket if Valkey is unreachable so a
// cache outage degrades protection instead of taking all Supply traffic down.
func (l *Limiter) AllowContext(ctx context.Context, key string, rate int) bool {
	if rate <= 0 {
		return true
	}
	l.mu.Lock()
	caller := l.remote
	l.mu.Unlock()
	if caller != nil {
		reply, err := caller.Do(ctx, "EVAL", sharedBucketScript, "1", "ssp:rate:"+key, strconv.Itoa(rate))
		if err == nil {
			switch value := reply.(type) {
			case int64:
				return value == 1
			}
		}
	}
	return l.Allow(key, rate)
}
