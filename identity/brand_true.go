//go:build qualitylive && consentlive

package identity

func (s ConsentScope) validBrand() bool {
	return s.Provider == "synthetic" && s.Region == "test" && s.Recipient == "dsp-brand-a" && consentDigest.MatchString(s.SubjectRef) && consentDigest.MatchString(s.RequestBinding)
}
