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
