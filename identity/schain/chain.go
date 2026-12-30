// Package schain parses unverified single-impression OpenRTB 2.6 supply claims.
package schain

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Report struct {
	Origin, Trust string
	Chain         *Chain
}
type Chain struct {
	Version  string `json:"ver"`
	Complete int    `json:"complete"`
	Nodes    []Node `json:"nodes"`
}
type Node struct {
	ASI string `json:"asi"`
	SID string `json:"sid"`
	HP  int    `json:"hp"`
}

var errInvalid = errors.New("invalid single-impression supply chain")

// Read rejects ambiguous keys before either service decodes the same body.
// Absence and syntactically valid claims both carry unknown seller trust.
func Read(body []byte) (Report, error) {
	if len(body) > 256<<10 || !utf8.Valid(body) || !json.Valid(body) {
		return Report{}, errInvalid
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if !unique(d, 0) {
		return Report{}, errInvalid
	}
	var root map[string]json.RawMessage
	var imps []map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil || json.Unmarshal(root["imp"], &imps) != nil || len(imps) != 1 || imps[0] == nil {
		return Report{}, errInvalid
	}
	r := Report{Origin: "source.schain", Trust: "unknown"}
	if root["source"] == nil {
		return r, nil
	}
	var src map[string]json.RawMessage
	if json.Unmarshal(root["source"], &src) != nil || src == nil {
		return Report{}, errInvalid
	}
	raw := src["schain"]
	if raw == nil {
		return r, nil
	}
	return parse(raw, r)
}
func parse(raw json.RawMessage, r Report) (Report, error) {
	var c map[string]json.RawMessage
	var nodes []map[string]json.RawMessage
	if json.Unmarshal(raw, &c) != nil || str(c["ver"]) != "1.0" || bit(c["complete"]) < 0 || json.Unmarshal(c["nodes"], &nodes) != nil || len(nodes) < 1 || len(nodes) > 16 {
		return Report{}, errInvalid
	}
	r.Chain = &Chain{Version: "1.0", Complete: bit(c["complete"])}
	seen := map[[2]string]bool{}
	for _, n := range nodes {
		asi, sid, hp := str(n["asi"]), str(n["sid"]), bit(n["hp"])
		if !domain(asi) || badSID(sid) || hp < 0 {
			return Report{}, errInvalid
		}
		key := [2]string{strings.ToLower(asi), sid}
		if seen[key] {
			return Report{}, errInvalid
		}
		seen[key] = true
		r.Chain.Nodes = append(r.Chain.Nodes, Node{key[0], sid, hp})
	}
	return r, nil
}

func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}
func bit(raw json.RawMessage) int {
	switch string(raw) {
	case "0":
		return 0
	case "1":
		return 1
	}
	return -1
}

func domain(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-", c) {
				return false
			}
		}
	}
	return strings.Trim(s[strings.LastIndexByte(s, '.')+1:], "0123456789") != ""
}

// json.Valid has already checked delimiters and token types.
func unique(d *json.Decoder, depth int) bool {
	if depth > 32 {
		return false
	}
	tok, err := d.Token()
	if err != nil {
		return false
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if tok == json.Delim('{') {
			k, e := d.Token()
			key, ok := k.(string)
			if e != nil || !ok || seen[strings.ToLower(key)] {
				return false
			}
			seen[strings.ToLower(key)] = true
		}
		if !unique(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func badSID(sid string) bool {
	return len(sid) == 0 || len(sid) > 64 || strings.ContainsRune(sid, utf8.RuneError) || strings.IndexFunc(sid, func(c rune) bool { return !unicode.IsGraphic(c) || unicode.IsSpace(c) }) >= 0
}
