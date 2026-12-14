// Command bid-sim compares fixed and target bids on a synthetic offline scenario.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/prediction"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/simulation"
)

func run() error {
	path := flag.String("model", "", "tenant-bound model file")
	digest := flag.String("sha256", "", "trusted model checksum")
	tenant := flag.String("tenant", "", "tenant hex ID")
	synthetic := flag.Bool("allow-synthetic", false, "permit synthetic test model")
	flag.Parse()
	m, err := prediction.OpenShadow(*path, *digest, *tenant, *synthetic)
	if err != nil {
		return err
	}
	var s simulation.Scenario
	d := json.NewDecoder(os.Stdin)
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("unexpected trailing input")
	}
	results, err := simulation.Replay(s, m.Score)
	if err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(map[string]any{"simulation": true, "currency": s.Currency, "sha256": *digest, "results": results})
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
