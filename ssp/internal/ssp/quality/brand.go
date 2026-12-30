package quality

import (
	"sync"
	"time"
)

type ContentKey struct {
	Scope   Scope
	Host    string
	Version uint64
}

type Risk uint8

const (
	Low Risk = iota + 1
	Moderate
	High
)

// Classification is an offline synthetic fixture. The only supported IAB
// Content Taxonomy 3.0 category is 1 (Automotive). Risk is a local scale.
type Classification struct {
	Key                ContentKey
	Taxonomy, Category string
	Risk               Risk
	Revision           uint64
	From, Until        time.Time
}

type Suitability struct {
	Tenant, Advertiser Ref
	Version            uint64
	AllowedHost        string
	MaxRisk            Risk
}

// BrandSlot separates publication by a trusted offline worker from a read-only
// shadow observation. Rotate the slot on policy or content changes. Never
// derive either key from bid extensions. No outcome grants serving authority.
func BrandSlot(key ContentKey, p Suitability) (publish func(Classification) bool, observe func(ContentKey, Ref, time.Time) Outcome) {
	var mu sync.RWMutex
	var current Classification
	valid := p.validFor(key)
	publish = func(c Classification) bool {
		mu.Lock()
		defer mu.Unlock()
		if !valid || c.Key != key || c.Revision <= current.Revision {
			return false
		}
		current = Classification{Revision: c.Revision}
		if !c.supported() {
			return false
		}
		current = c
		return true
	}
	observe = func(k ContentKey, a Ref, now time.Time) Outcome {
		mu.RLock()
		c := current
		mu.RUnlock()
		switch {
		case k != key || a != p.Advertiser || c.Key != key || now.Before(c.From) || !now.Before(c.Until):
			return Unknown
		case k.Host != p.AllowedHost || c.Risk == High && p.MaxRisk < High:
			return Block
		case c.Risk > p.MaxRisk:
			return Review
		default:
			return Allow
		}
	}
	return publish, observe
}

func (p Suitability) validFor(key ContentKey) bool {
	return key.Scope.valid() && localDomain(key.Host) && key.Version != 0 && p.Tenant == key.Scope.Tenant && p.Advertiser != (Ref{}) && p.Version != 0 && localDomain(p.AllowedHost) && p.MaxRisk >= Low && p.MaxRisk <= High
}
func (c Classification) supported() bool {
	return c.Taxonomy == "3.0" && c.Category == "1" && c.Risk >= Low && c.Risk <= High && !c.From.IsZero() && c.Until.After(c.From) && c.Until.Sub(c.From) <= 24*time.Hour
}
