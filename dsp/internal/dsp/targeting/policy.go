// Package targeting compiles an optional synthetic context filter. A match
// never grants consent, authorizes a bid or replaces legacy eligibility.
package targeting

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
)

var ErrPolicy = errors.New("invalid targeting policy")

type ID [16]byte
type Scope struct {
	Tenant, Line ID
	Revision     uint64
}

type Policy struct {
	scope   Scope
	zone    *time.Location
	rules   map[string][]string
	windows map[string][]window
}

// Compile consumes a standalone v1 extension, never an old targeting_spec.
// All slices and maps are owned by the compiled policy.
func Compile(scope Scope, raw []byte) (Policy, error) {
	if scope.Tenant == (ID{}) || scope.Line == (ID{}) || scope.Revision == 0 || len(raw) > 16384 {
		return Policy{}, ErrPolicy
	}
	p := Policy{scope: scope, rules: make(map[string][]string), windows: make(map[string][]window)}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return Policy{}, ErrPolicy
	}
	if !p.decodeFields(d) {
		return Policy{}, ErrPolicy
	}
	return p, nil
}

func (p *Policy) decodeFields(d *json.Decoder) bool {
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || seen[name] || !p.field(d, name) {
			return false
		}
		seen[name] = true
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return false
	}
	if _, err := d.Token(); err != io.EOF || !seen["version"] || len(p.rules) == 0 || (p.zone != nil) != (len(p.windows) > 0) {
		return false
	}
	return true
}

func (p *Policy) field(d *json.Decoder, name string) bool {
	switch name {
	case "version":
		var v int
		return d.Decode(&v) == nil && v == 1
	case "zone":
		var zone string
		if d.Decode(&zone) != nil || len(zone) > 64 || zone != "UTC" && !strings.Contains(zone, "/") {
			return false
		}
		loc, err := time.LoadLocation(zone)
		p.zone = loc
		return err == nil
	}
	return p.dimension(d, name)
}
func (p *Policy) dimension(d *json.Decoder, name string) bool {
	kind, dim, _ := strings.Cut(name, ".")
	var values []string
	if kind != "include" && kind != "exclude" || d.Decode(&values) != nil || len(values) == 0 || len(values) > 64 {
		return false
	}
	for i, v := range values {
		if slices.Contains(values[:i], v) {
			return false
		}
		if dim == "daypart" {
			w, ok := parseWindow(v)
			if !ok {
				return false
			}
			p.windows[kind] = append(p.windows[kind], w)
		} else if !supported(dim, v) {
			return false
		}
	}
	p.rules[name] = values
	return true
}

// A finite fixture vocabulary avoids ingesting free text, identifiers or coordinates.
func supported(dim, v string) bool {
	switch dim {
	case "country":
		return slices.Contains([]string{"US", "JP"}, v)
	case "region":
		return slices.Contains([]string{"US-CA", "US-NY", "JP-13"}, v)
	case "device":
		return slices.Contains([]string{"mobile", "desktop", "tablet"}, v)
	case "os":
		return slices.Contains([]string{"ios", "android", "linux"}, v)
	case "version":
		return slices.Contains([]string{"ios/17.1", "android/14", "linux/6"}, v)
	case "language":
		return slices.Contains([]string{"en", "ja", "zh"}, v)
	case "carrier":
		return slices.Contains([]string{"test-a", "test-b"}, v)
	case "weather":
		return slices.Contains([]string{"rain", "clear", "snow"}, v)
	}
	return false
}
