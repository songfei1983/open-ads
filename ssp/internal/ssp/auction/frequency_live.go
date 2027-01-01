//go:build frequencylive

package auction

// PinImpression is available only to trusted synthetic assembly.
func (r *Request) PinImpression(id, seat string) { r.pinnedImp = id; r.pinnedSeat = seat }

func (r Request) FrequencyWire() ([]byte, error) {
	b, _, err := encodeBidRequest(r, false)
	return b, err
}
