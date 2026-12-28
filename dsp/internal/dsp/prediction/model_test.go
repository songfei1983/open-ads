package prediction

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"testing"
)

func TestPyTorchParity(t *testing.T) {
	data, err := os.ReadFile("testdata/synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	const version = "ec1992ab0780000d1b6b7f2199b3b0fff7ee58efad0967509aab2ef3eb218960"
	m, err := Load(data, version, true)
	if err != nil {
		t.Fatal(err)
	}
	// torch.sigmoid, float64. Third placement is cold.
	for i, want := range [][2]float64{{0.050043182999335245, 0.0989358147281197}, {0.09996858709046123, 0.04042582397665898}, {0.07504249575042499, 0.06058588548601865}} {
		a, b, ok := m.Score(fmt.Sprintf("%032d", i+1))
		if !ok || math.Abs(a-want[0]) > 1e-12 || math.Abs(b-want[1]) > 1e-12 {
			t.Fatalf("placement %d: %v %v", i+1, a, b)
		}
	}
	if _, _, ok := m.Score(""); ok {
		t.Fatal("accepted empty tag")
	}
	if _, err := Load(data, version, false); err == nil {
		t.Fatal("accepted synthetic model")
	}
	if _, err := Load(append(data, ' '), version, true); err == nil {
		t.Fatal("accepted digest mismatch")
	}
	for _, pair := range [][2]string{{"schema\": 1", "schema\": 2"}, {"placement_hex", "unknown"}, {"-0.43183700307136386", "null"}, {"-0.43183700307136386", "1000"}} {
		bad := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if _, err := Load(bad, fmt.Sprintf("%x", sha256.Sum256(bad)), true); err == nil {
			t.Fatal(pair)
		}
	}
}

func TestOpenShadowBoundaries(t *testing.T) {
	const path = "testdata/tenant.json"
	const tenant = "00000000000000000000000000000001"
	const other = "00000000000000000000000000000003"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, tc := range []struct {
		file, sum, id string
		dev           bool
	}{
		{path, digest, other, true}, {path, digest, tenant, false}, {path, digest, "", true},
		{path, digest[:63], tenant, true}, {"testdata", digest, tenant, true}, {"testdata/missing", digest, tenant, true},
	} {
		if m, err := OpenShadow(tc.file, tc.sum, tc.id, tc.dev); err == nil || m != nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	m, err := OpenShadow(path, digest, tenant, true)
	if err != nil {
		t.Fatal(err)
	}
	if m.Cold(tenant) || !m.Cold(other) {
		t.Fatal("incorrect placement prior selection")
	}
	for _, model := range []*Model{nil, {}, m} {
		id := tenant
		if model == m {
			id = "A" + tenant[1:]
		}
		if a, b, ok := model.Score(id); ok || a != 0 || b != 0 {
			t.Fatalf("invalid score %v %v %v", a, b, ok)
		}
	}
}

func TestRegressionLimits(t *testing.T) {
	const id = "00000000000000000000000000000001"
	for _, tc := range []struct {
		bias, weight string
		valid        bool
	}{
		{"50", "-50", true}, {"-50", "50", true}, {"-50.01", "50", false}, {"50", "50.01", false}, {"null", "0", false},
	} {
		data := fmt.Appendf(nil, `{"schema":1,"feature":"placement_hex","synthetic":false,"models":{"ctr":{"bias":%s,"weights":{"%s":%s}},"cvr":{"bias":0,"weights":{"%s":0}}}}`, tc.bias, id, tc.weight, id)
		m, err := Load(data, fmt.Sprintf("%x", sha256.Sum256(data)), false)
		if (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
		if tc.valid {
			if a, b, ok := m.Score(id); !ok || a != 0.5 || b != 0.5 {
				t.Fatalf("boundary score %v %v %v", a, b, ok)
			}
		}
	}
}
