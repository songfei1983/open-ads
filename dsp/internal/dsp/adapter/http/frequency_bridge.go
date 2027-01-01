//go:build frequencylive && consentlive && frequencybridge && budgetpair

package http

import "crypto/sha256"

// PinFrequencyRequests is configured before serving one authenticated seat.
// Check exact bytes after authentication, before conversion drops imp.id.
func (s *Server) PinFrequencyRequests(pins [][32]byte) {
	allowed := make(map[[32]byte]bool, len(pins))
	for _, pin := range pins {
		allowed[pin] = true
	}
	s.checkContext = func(body []byte) bool { return len(s.inboundSeats) == 1 && allowed[sha256.Sum256(body)] }
}
