package identity

import (
	"encoding/json"
	"regexp"
	"strings"
)

// EventKey is the comparable, source-local identity of a measurement fact.
type EventKey struct {
	Tenant, Source, EventID string
}

var currencyCode = regexp.MustCompile("^[A-Z]{3}$")

// MeasurementKey checks only the v1 key and optional money pair on decoded
// fields. It does not authorize ingestion or validate event-specific payloads.
func MeasurementKey(fields map[string]json.RawMessage) (EventKey, bool) {
	var key EventKey
	if string(fields["schema_version"]) != "1" || !validMoney(fields) {
		return EventKey{}, false
	}
	for name, target := range map[string]*string{"tenant": &key.Tenant, "source": &key.Source, "event_id": &key.EventID} {
		if json.Unmarshal(fields[name], target) != nil || *target == "" || strings.TrimSpace(*target) != *target {
			return EventKey{}, false
		}
	}
	return key, true
}

func validMoney(fields map[string]json.RawMessage) bool {
	currency, hasCurrency := fields["currency"]
	amount, hasAmount := fields["amount_micros"]
	if !hasCurrency && !hasAmount {
		return true
	}
	var code string
	var micros *int64
	return json.Unmarshal(currency, &code) == nil && currencyCode.MatchString(code) && json.Unmarshal(amount, &micros) == nil && micros != nil
}
