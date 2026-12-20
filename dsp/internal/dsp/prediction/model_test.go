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
