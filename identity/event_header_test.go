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
