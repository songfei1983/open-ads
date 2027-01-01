//go:build loadpair && targetinglive

package targeting

// ScanReference retains the exact authorized field union and every predicate.
// With no postings, refine evaluates every rank in the original manifest.
func (x *Index) ScanReference() *Index {
	copyIndex := *x
	copyIndex.dimensions = nil
	return &copyIndex
}
