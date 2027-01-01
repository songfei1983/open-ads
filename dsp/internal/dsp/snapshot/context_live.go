//go:build targetinglive

package snapshot

// PreviewRanks validates and detaches the same line order used by Recall.
// The returned slice owns a private manifest, never the registered one.
func PreviewRanks(m *Manifest) ([]Candidate, error) {
	if err := Validate(m); err != nil {
		return nil, err
	}
	frozen := clone(m)
	order := buildIndex(frozen).ids
	out := make([]Candidate, 0, len(order))
	for _, id := range order {
		line := frozen.LineItems[id]
		out = append(out, Candidate{Item: line, Campaign: frozen.Campaigns[line.CampaignID], Creatives: frozen.Creatives})
	}
	return out, nil
}
