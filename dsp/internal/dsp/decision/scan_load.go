//go:build loadpair && targetinglive

package decision

// ScanReference changes only recall. Source checks, old eligibility and no-bid stay intact.
func (b *PreviewBook) ScanReference() *PreviewBook {
	copyBook := *b
	copyBook.index = b.index.ScanReference()
	return &copyBook
}
