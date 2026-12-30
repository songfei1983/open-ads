package schain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const node = `{"asi":"Seller.Test","sid":"s1","hp":1,"rid":"secret"}`
const good = `{"imp":[{}],"source":{"schain":{"ver":"1.0","complete":0,"nodes":[` + node + `]}}}`

func TestRead(t *testing.T) {
	for _, raw := range []string{good, `{"imp":[{}]}`, `{"imp":[{}],"source":{}}`} {
		r, err := Read([]byte(raw))
		if err != nil || r.Trust != "unknown" || r.Origin != "source.schain" || (r.Chain == nil) != (raw != good) {
			t.Fatal(raw)
		}
		if r.Chain != nil {
			b, e := json.Marshal(r.Chain)
			if e != nil || string(b) != `{"ver":"1.0","complete":0,"nodes":[{"asi":"seller.test","sid":"s1","hp":1}]}` {
				t.Fatal(string(b))
			}
		}
	}
	nodes := make([]string, 0, 17)
	for i := range 17 {
		nodes = append(nodes, fmt.Sprintf(`{"asi":"seller.test","sid":"%064d","hp":0}`, i))
		_, err := Read([]byte(strings.Replace(good, node, strings.Join(nodes, ","), 1)))
		if (err == nil) != (i < 16) {
			t.Fatal(i)
		}
	}
}

func TestInvalid(t *testing.T) {
	bad := append(make([]string, 0, 32), "{", good+good, strings.Repeat(" ", 262145), `{"imp":[{},{}]}`, `{"imp":[null]}`, `{"imp":[{}],"source":null}`, `{"imp":[{}],"source":{"schain":null}}`)
	for _, p := range [][2]string{{node, ""}, {node, node + "," + strings.ToLower(node)}, {"1.0", "1.1"}, {":0", ":false"}, {":0", ":null"}, {":0", ":2"}, {":1", ":1.0"}, {":1", ":-1"}, {":1", ":\"1\""}, {`"hp":1`, `"hp":1,"hp":0`}, {`"hp"`, `"Hp"`}, {"s1", ""}, {"s1", strings.Repeat("a", 65)}, {"s1", `a\n`}, {"imp", "Imp"}} {
		bad = append(bad, strings.Replace(good, p[0], p[1], 1))
	}
	for _, domain := range []string{"127.0.0.1", "localhost", "-bad.test", "bad-.test", "a..b", "a.b/", "a.1", "a_b.test", strings.Repeat("x", 64) + ".test", strings.Repeat("aa.", 85) + "test"} {
		bad = append(bad, strings.Replace(good, "Seller.Test", domain, 1))
	}
	for i, raw := range bad {
		if _, err := Read([]byte(raw)); err == nil {
			t.Errorf("accepted %d", i)
		}
	}
}
