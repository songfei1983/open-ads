package identity_test

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

func TestMeasurementV1EventHeader(t *testing.T) {
	sample := measurementExample(t)["event"]
	parse := func(changes map[string]any) (identity.EventKey, bool) {
		e := maps.Clone(sample)
		maps.Copy(e, changes)
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		return identity.MeasurementKey(fields)
	}
	key, ok := parse(nil)
	if !ok || key != (identity.EventKey{Tenant: "fixture-a", Source: "ssp", EventID: "event-a"}) {
		t.Fatal("golden key")
	}
	for k, v := range map[string]string{"tenant": "fixture-b", "source": "dsp", "event_id": "event-b"} {
		if other, ok := parse(map[string]any{k: v}); !ok || other == key {
			t.Fatal(k)
		}
	}
	for _, n := range []int64{-1000, 0, 2000} {
		if got, ok := parse(map[string]any{"currency": "USD", "amount_micros": n}); !ok || got != key {
			t.Fatal(n)
		}
	}
	for i, bad := range []map[string]any{
		{"schema_version": 2}, {"schema_version": "1"}, {"tenant": ""}, {"source": " "}, {"event_id": nil},
		{"currency": "USD"}, {"amount_micros": 0}, {"currency": "USD", "amount_micros": nil},
		{"currency": nil, "amount_micros": nil}, {"currency": "USD", "amount_micros": 0.1},
		{"currency": "USD", "amount_micros": "1"}, {"currency": "usd", "amount_micros": 1},
		{"currency": "USD", "amount_micros": json.Number("9223372036854775808")},
	} {
		if got, ok := parse(bad); ok || got != (identity.EventKey{}) {
			t.Fatalf("accepted invalid case %d", i)
		}
	}
}

func TestMeasurementV1EventUTC(t *testing.T) {
	raw, err := json.Marshal(measurementExample(t)["event"])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"occurred_at", "received_at"} {
		original := fields[name]
		delete(fields, name)
		if _, ok := identity.MeasurementKey(fields); ok {
			t.Fatal("missing", name)
		}
		for _, bad := range []string{`null`, `0`, `"2026-02-30T00:00:00Z"`, `"2026-12-29T00:00:00"`, `"2026-12-29T00:00:00+09:00"`} {
			fields[name] = json.RawMessage(bad)
			if _, ok := identity.MeasurementKey(fields); ok {
				t.Fatal(name, bad)
			}
		}
		fields[name] = json.RawMessage(`"2026-12-29T00:00:01.125+00:00"`)
		if _, ok := identity.MeasurementKey(fields); !ok {
			t.Fatal(name)
		}
		fields[name] = original
	}
}

func eventFields(t *testing.T, kind string) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(measurementExample(t)["event"])
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]json.RawMessage
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f["event_type"], err = json.Marshal(kind)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestMeasurementV1Types(t *testing.T) {
	for _, kind := range []string{"bid", "win", "loss", "load", "impression", "viewable", "billable"} {
		f := eventFields(t, kind)
		if _, ok := identity.MeasurementKey(f); !ok {
			t.Fatal(kind)
		}
		for _, id := range []string{"auction_id", "imp_id", "bid_id"} {
			bad := maps.Clone(f)
			delete(bad, id)
			if _, ok := identity.MeasurementKey(bad); ok {
				t.Fatal(kind, id)
			}
		}
	}
	f := eventFields(t, "opportunity")
	delete(f, "bid_id")
	if _, ok := identity.MeasurementKey(f); !ok {
		t.Fatal("pre-bid")
	}
	delete(f, "imp_id")
	if _, ok := identity.MeasurementKey(f); ok {
		t.Fatal("missing imp")
	}
	for _, bad := range []string{"", "null", "1", `""`, `"IMPRESSION"`, `"unknown"`} {
		f := eventFields(t, "impression")
		f["event_type"] = json.RawMessage(bad)
		if _, ok := identity.MeasurementKey(f); ok {
			t.Fatal(bad)
		}
	}
}

func TestMeasurementV1Nullable(t *testing.T) {
	for _, name := range []string{"config_version", "policy_version", "model_version", "experiment_version"} {
		f := eventFields(t, "impression")
		f[name] = json.RawMessage("null")
		if _, ok := identity.MeasurementKey(f); !ok {
			t.Fatal(name)
		}
		for _, bad := range []string{"false", "{}", "0", `""`} {
			f[name] = json.RawMessage(bad)
			if _, ok := identity.MeasurementKey(f); ok {
				t.Fatal(name, bad)
			}
		}
		delete(f, name)
		if _, ok := identity.MeasurementKey(f); ok {
			t.Fatal("missing", name)
		}
	}
	for _, name := range []string{"synthetic", "event_type"} {
		f := eventFields(t, "impression")
		delete(f, name)
		if _, ok := identity.MeasurementKey(f); ok {
			t.Fatal(name)
		}
	}
}

func TestMeasurementV1Refund(t *testing.T) {
	f := eventFields(t, "click")
	for _, id := range []string{"auction_id", "imp_id", "bid_id"} {
		delete(f, id)
	}
	if _, ok := identity.MeasurementKey(f); !ok {
		t.Fatal("unmatched click")
	}
	f["event_type"] = json.RawMessage(`"conversion"`)
	f["amount_micros"] = json.RawMessage("6000")
	f["currency"] = json.RawMessage(`"USD"`)
	link, ok := identity.MeasurementKey(f)
	if !ok {
		t.Fatal("purchase")
	}
	r := maps.Clone(f)
	r["event_type"] = json.RawMessage(`"refund"`)
	r["amount_micros"] = json.RawMessage("-1000")
	r["event_id"] = json.RawMessage(`"refund-a"`)
	if !identity.RefundOf(r, f, link) || identity.RefundOf(r, f, identity.EventKey{}) {
		t.Fatal("link")
	}
	for name, value := range map[string]string{"tenant": `"other"`, "source": `"other"`, "event_id": `"event-a"`, "currency": `"EUR"`, "amount_micros": "-6001", "bid_id": "42"} {
		bad := maps.Clone(r)
		bad[name] = json.RawMessage(value)
		if identity.RefundOf(bad, f, link) {
			t.Fatal(name)
		}
	}
	r["amount_micros"] = json.RawMessage("1000")
	if identity.RefundOf(r, f, link) {
		t.Fatal("positive refund")
	}
}
