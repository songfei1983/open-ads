package identity

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

// EventKey is the comparable, source-local identity of a measurement fact.
type EventKey struct {
	Tenant, Source, EventID string
}

var currencyCode = regexp.MustCompile("^[A-Z]{3}$")

// MeasurementKey validates v1 metadata and stage identifiers on decoded fields.
// The caller still owns provenance, uniqueness and cross-event reconciliation.
func MeasurementKey(fields map[string]json.RawMessage) (EventKey, bool) {
	if !validStage(fields) || !validVersions(fields) {
		return EventKey{}, false
	}
	var key EventKey
	if string(fields["schema_version"]) != "1" || !validMoney(fields) || !eventUTC(fields["occurred_at"]) || !eventUTC(fields["received_at"]) {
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

func eventUTC(raw json.RawMessage) bool {
	var stamp string
	if json.Unmarshal(raw, &stamp) != nil || (!strings.HasSuffix(stamp, "Z") && !strings.HasSuffix(stamp, "+00:00")) {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, stamp)
	return err == nil
}

func validVersions(f map[string]json.RawMessage) bool {
	if string(f["synthetic"]) != "true" && string(f["synthetic"]) != "false" {
		return false
	}
	for _, name := range []string{"config_version", "policy_version", "model_version", "experiment_version"} {
		raw := f[name]
		if string(raw) == "null" {
			continue
		}
		var n uint64
		if name != "policy_version" && eventText(raw) {
			continue
		}
		if json.Unmarshal(raw, &n) != nil || n == 0 {
			return false
		}
	}
	return true
}

func eventText(raw json.RawMessage) bool {
	var text string
	return json.Unmarshal(raw, &text) == nil && text != "" && strings.TrimSpace(text) == text
}

func validStage(f map[string]json.RawMessage) bool {
	var kind string
	if json.Unmarshal(f["event_type"], &kind) != nil {
		return false
	}
	switch kind {
	case "opportunity":
		return eventText(f["auction_id"]) && eventText(f["imp_id"]) && (f["bid_id"] == nil || string(f["bid_id"]) == "null")
	case "bid", "win", "loss", "load", "impression", "viewable", "billable":
		return eventText(f["auction_id"]) && eventText(f["imp_id"]) && eventText(f["bid_id"])
	case "click", "conversion", "refund":
		if !validAttributionIDs(f) {
			return false
		}
		var amount int64
		return kind != "refund" || (json.Unmarshal(f["amount_micros"], &amount) == nil && amount < 0)
	}
	return false
}

// RefundOf checks a resolved same-source event link and a negative delta.
// Cumulative refund totals must first be differenced by the order authority.
func RefundOf(refund, original map[string]json.RawMessage, link EventKey) bool {
	key, ok := MeasurementKey(refund)
	parent, valid := MeasurementKey(original)
	if !ok || !valid || parent != link || key == parent || key.Tenant != parent.Tenant || key.Source != parent.Source {
		return false
	}
	var delta, gross int64
	return string(refund["event_type"]) == `"refund"` && string(original["event_type"]) == `"conversion"` &&
		string(refund["currency"]) == string(original["currency"]) && json.Unmarshal(refund["amount_micros"], &delta) == nil &&
		json.Unmarshal(original["amount_micros"], &gross) == nil && gross > 0 && delta >= -gross
}

func validAttributionIDs(f map[string]json.RawMessage) bool {
	// SSP clicks can precede impressions. DSP order snapshots carry only
	// a click reference. Never manufacture identifiers before attribution.
	for _, name := range []string{"auction_id", "imp_id", "bid_id"} {
		if raw := f[name]; raw != nil && string(raw) != "null" && !eventText(raw) {
			return false
		}
	}
	return true
}
