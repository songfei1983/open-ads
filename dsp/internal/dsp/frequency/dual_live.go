//go:build frequencylive

package frequency

type attemptKey struct {
	generation, policy uint64
	Bid
	reservation string
	hold        [32]byte
}
type verdict uint8

const (
	unknown verdict = iota
	refused
	confirmed
)

type budgetResult struct {
	key     attemptKey
	status  verdict
	receipt [32]byte
}
type frequencyResult struct {
	key    attemptKey
	status verdict
}

// Only a trusted adapter may supply a verified durable non-issuance seal.
// This is not an SSP no-event proof.
type neverIssued struct {
	key           attemptKey
	receipt, seal [32]byte
}
type admissionStep uint8

const (
	observeOnly admissionStep = iota
	dualReady
	compensationCandidate
)

// Classify fresh authoritative results only. No retry, release, or bid IO.
// Recovery observations cannot be passed as fresh confirmations.
func coordinate(k attemptKey, b budgetResult, f frequencyResult, p *neverIssued) admissionStep {
	if !(Request{Bid: k.Bid, Generation: k.generation, PolicyVersion: k.policy}).bound() || k.reservation == "" || k.hold == ([32]byte{}) {
		return observeOnly
	}
	if b.key != k || f.key != k || b.status != confirmed || b.receipt == ([32]byte{}) {
		return observeOnly
	}
	if f.status == confirmed && p == nil {
		return dualReady
	}
	if f.status == refused && p != nil && p.key == k && p.receipt == b.receipt && p.seal != ([32]byte{}) {
		return compensationCandidate
	}
	return observeOnly
}
