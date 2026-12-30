//go:build !qualitylive || !consentlive

package identity

func (ConsentScope) validBrand() bool { return false }
