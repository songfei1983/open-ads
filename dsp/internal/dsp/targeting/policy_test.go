package targeting

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

var scope = Scope{Tenant: ID{1}, Line: ID{2}, Revision: 3}
var instant = time.Date(2026, 3, 8, 6, 30, 0, 0, time.UTC)

func fixture() Input {
	return Input{Scope: scope, At: instant, Opportunity: ID{4}, Signals: Snapshot{Tenant: scope.Tenant, Opportunity: ID{4}, Source: "synthetic", From: instant, Until: instant.Add(time.Minute), Values: map[string]string{"country": "US", "region": "US-CA", "device": "mobile", "os": "ios", "version": "ios/17.1", "language": "en", "carrier": "test-a"}, Weather: Forecast{Region: "US-CA", Profile: "rain", From: instant, Until: instant.Add(time.Minute)}}}
}
func mustCompile(t *testing.T, json string) Policy {
	t.Helper()
	p, err := Compile(scope, []byte(json))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func TestScopeAndDimensions(t *testing.T) {
	raw := []byte(`{"version":1,"include.country":["JP","US"],"exclude.country":["JP"],"include.region":["US-CA"],"include.device":["mobile"],"include.os":["ios"],"include.version":["ios/17.1"],"include.language":["en"],"include.carrier":["test-a"],"include.weather":["rain"]}`)
	p, err := Compile(scope, raw)
	if err != nil {
		t.Fatal(err)
	}
	copy(raw, bytes.Repeat([]byte{'x'}, len(raw)))
	if !p.Match(fixture()) || (Policy{}).Match(fixture()) {
		t.Fatal("snapshot")
	}
	for _, key := range []string{"country", "region", "device", "os", "version", "language", "carrier"} {
		in := fixture()
		delete(in.Signals.Values, key)
		if p.Match(in) {
			t.Fatal(key)
		}
	}
	for _, edit := range []func(*Input){
		func(i *Input) { i.Scope.Revision++ }, func(i *Input) { i.Scope.Line[1] = 1 }, func(i *Input) { i.Signals.Tenant[0]++ }, func(i *Input) { i.Opportunity = ID{} }, func(i *Input) { i.Signals.Opportunity[1] = 1 }, func(i *Input) { i.Signals.Source = "client" }, func(i *Input) { i.Signals.Until = i.At }, func(i *Input) { i.Signals.From = i.At.Add(time.Second) }, func(i *Input) { i.Signals.Weather.Region = "JP-13" }, func(i *Input) { i.Signals.Weather.From = i.At.Add(time.Second) }, func(i *Input) { i.Signals.Weather.Until = i.At }, func(i *Input) { i.Signals.Values["language"] = "ja" },
	} {
		in := fixture()
		edit(&in)
		if p.Match(in) {
			t.Fatal("invalid grant or dimension")
		}
	}
}
func TestExclusions(t *testing.T) {
	p := mustCompile(t, `{"version":1,"include.language":["en","ja"],"exclude.language":["en"]}`)
	in := fixture()
	if p.Match(in) {
		t.Fatal("exclude")
	}
	in.Signals.Values["language"] = "ja"
	if !p.Match(in) {
		t.Fatal("OR")
	}
	for key, value := range map[string]string{"weather": "snow", "country": "JP", "version": "android/14", "region": "JP-13"} {
		p = mustCompile(t, `{"version":1,"exclude.`+key+`":["`+value+`"]}`)
		in = fixture()
		if !p.Match(in) {
			t.Fatal(key)
		}
		in.Signals.Values[key] = "unknown"
		in.Signals.Weather.Profile = ""
		if p.Match(in) {
			t.Fatal("unknown", key)
		}
	}
}
func TestSchemaDenials(t *testing.T) {
	for _, raw := range []string{"", strings.Repeat(" ", 16385), "null", "[]", "{}", `{"version":1}`, `{"version":2,"include.os":["ios"]}`, `{"version":1,"version":1,"include.os":["ios"]}`, `{"version":1,"include.os":["ios"],"include.os":[]}`, `{"version":1,"include.os":["ios"]}{}`, `{"include.os":["ios"]}`, `{"version":1,"include.os":null}`, `{"version":1,"exclude.os":[]}`, `{"version":1,"include.os":["ios","ios"]}`, `{"version":1,"include.lat":["42"]}`, `{"version":1,"include.version":["ios/17.x"]}`, `{"version":1,"include.country":["ZZ"]}`, `{"version":1,"zone":"Local","include.daypart":["Mon 12:00-13:00"]}`, `{"version":1,"zone":"Bad/Zone","include.daypart":["Mon 12:00-13:00"]}`, `{"version":1,"include.daypart":["Mon 12:00-13:00"]}`, `{"version":1,"zone":"UTC","include.os":["ios"]}`, `{"version":1,"zone":"UTC","include.daypart":["Mon 12:00-12:00"]}`, `{"version":1,"zone":"UTC","include.daypart":["Mon 24:01-00:00"]}`} {
		if _, err := Compile(scope, []byte(raw)); !errors.Is(err, ErrPolicy) {
			t.Fatal("accepted", raw[:min(len(raw), 60)])
		}
	}
	if _, err := Compile(Scope{}, []byte(`{"version":1,"include.os":["ios"]}`)); err == nil {
		t.Fatal("scope")
	}
}
func TestWallClock(t *testing.T) {
	for _, tc := range []struct {
		window, utc string
		want        bool
	}{
		{"Sat 22:00-02:00", "2026-03-08T03:00:00Z", true}, {"Sat 22:00-02:00", "2026-03-08T06:59:59Z", true}, {"Sun 02:00-03:00", "2026-03-08T07:00:00Z", false}, {"Sun 01:00-02:00", "2026-11-01T05:30:00Z", true}, {"Sun 01:00-02:00", "2026-11-01T06:30:00Z", true}, {"Sun 01:00-02:00", "2026-11-01T07:00:00Z", false}, {"Mon 22:00-02:00", "2026-11-03T07:00:00Z", false},
	} {
		p := mustCompile(t, `{"version":1,"zone":"America/New_York","include.daypart":["`+tc.window+`"]}`)
		at, err := time.Parse(time.RFC3339, tc.utc)
		if err != nil {
			t.Fatal(err)
		}
		if p.Match(Input{Scope: scope, At: at}) != tc.want {
			t.Fatal(tc)
		}
	}
}

func TestLocalDayLength(t *testing.T) {
	p := mustCompile(t, `{"version":1,"zone":"America/New_York","include.daypart":["Sun 00:00-12:00","Sun 12:00-00:00"]}`)
	for _, tc := range []struct {
		month      time.Month
		day, hours int
	}{{time.March, 8, 23}, {time.November, 1, 25}} {
		start := time.Date(2026, tc.month, tc.day, 0, 0, 0, 0, time.UTC)
		count := 0
		for h := range 31 {
			if p.Match(Input{Scope: scope, At: start.Add(time.Duration(h) * time.Hour)}) {
				count++
			}
		}
		if count != tc.hours {
			t.Fatalf("got %d hours want %d", count, tc.hours)
		}
	}
}

func TestWindowVeto(t *testing.T) {
	p := mustCompile(t, `{"version":1,"zone":"UTC","include.daypart":["Sun 05:00-08:00"],"exclude.daypart":["Sun 06:00-07:00"]}`)
	if p.Match(fixture()) || !p.Match(Input{Scope: scope, At: instant.Add(time.Hour)}) {
		t.Fatal("time exclusion")
	}
}
