package quality

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/songfei1983/open-ads/identity/schain"
)

// Restricted synthetic profile. Unsupported syntax makes the whole release
// unavailable. No URLs, redirects, external reads or partial publications.
const maxDocument = 64 << 10

var domainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+test$`)
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func localDomain(name string) bool { return len(name) <= 253 && domainPattern.MatchString(name) }

func parseRelease(r Release, path []schain.Node) (Manifest, bool) {
	m := Manifest{Scope: r.Scope, Version: r.Version, Evidence: r.Evidence, AsOf: r.AsOf, ExpiresAt: r.ExpiresAt, Path: path}
	ads := directAds(r.Ads)
	if ads == nil || len(r.Sellers) > 16 {
		return Manifest{}, false
	}
	// A nonempty list with no match is an explicit negative, unlike a missing file.
	m.Ads = []Seller{}
	m.Sellers = []Seller{}
	for i, n := range path {
		if !localDomain(n.ASI) || !idPattern.MatchString(n.SID) {
			return Manifest{}, false
		}
		seller := Seller{ASI: n.ASI, SID: n.SID}
		if i == 0 && ads[seller] {
			m.Ads = append(m.Ads, seller)
		}
		roles := sellerRoles(r.Sellers[n.ASI])
		if roles == nil {
			return Manifest{}, false
		}
		role := roles[n.SID]
		if role == "BOTH" || i == 0 && role == "PUBLISHER" || i > 0 && role == "INTERMEDIARY" {
			m.Sellers = append(m.Sellers, seller)
		}
	}
	return m, true
}

func directAds(raw string) map[Seller]bool {
	if len(raw) > maxDocument || strings.Count(raw, "\n") > 256 {
		return nil
	}
	out := make(map[Seller]bool)
	for line := range strings.SplitSeq(raw, "\n") {
		if len(line) > 1024 {
			return nil
		}
		content, _, _ := strings.Cut(line, "#")
		if strings.TrimSpace(content) == "" {
			continue
		}
		fields := strings.Split(content, ",")
		if len(fields) != 3 {
			return nil
		}
		key := Seller{strings.ToLower(strings.TrimSpace(fields[0])), strings.TrimSpace(fields[1])}
		kind := strings.TrimSpace(fields[2])
		_, dup := out[key]
		if dup || !localDomain(key.ASI) || !idPattern.MatchString(key.SID) || kind != "DIRECT" && kind != "RESELLER" {
			return nil
		}
		out[key] = kind == "DIRECT"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type sellerFile struct {
	Sellers []struct {
		ID   string `json:"seller_id"`
		Role string `json:"seller_type"`
	} `json:"sellers"`
}

func sellerRoles(raw string) map[string]string {
	if len(raw) == 0 || len(raw) > maxDocument {
		return nil
	}
	// Canonical fixture schema fixes field order and rejects duplicate, alternate
	// or extra keys. Whitespace between JSON tokens is immaterial.
	var compact bytes.Buffer
	var file sellerFile
	if json.Compact(&compact, []byte(raw)) != nil || json.Unmarshal(compact.Bytes(), &file) != nil || len(file.Sellers) == 0 || len(file.Sellers) > 256 {
		return nil
	}
	canonical, err := json.Marshal(file)
	if err != nil || !bytes.Equal(canonical, compact.Bytes()) {
		return nil
	}
	out := make(map[string]string)
	for _, s := range file.Sellers {
		if !idPattern.MatchString(s.ID) || out[s.ID] != "" {
			return nil
		}
		switch s.Role {
		case "PUBLISHER", "INTERMEDIARY", "BOTH":
			out[s.ID] = s.Role
		default:
			return nil
		}
	}
	return out
}
