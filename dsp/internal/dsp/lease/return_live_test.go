//go:build frequencylive && budgetpair

package lease

import "testing"

func TestReturnProfileRejects(t *testing.T) {
	a := &ValkeyBudgetAllocator{tenant: "tenant", owner: "frequency-pair"}
	for _, bad := range []string{"missing", "amount", "scope", "lease", "consumed", "receipt"} {
		r := Reservation{ID: "res-one", LeaseIDs: map[string]string{}}
		for _, scope := range []string{"line:daily", "line:lifetime"} {
			if bad == "scope" && scope == "line:lifetime" {
				scope = "other"
			}
			r.Demands = append(r.Demands, Demand{ScopeID: scope, AmountMicros: 7})
			r.LeaseIDs[scope] = SyntheticLeaseID(r.ID, scope)
		}
		switch bad {
		case "missing":
			r.Demands = nil
		case "amount":
			r.Demands[1].AmountMicros++
		case "lease":
			r.LeaseIDs["line:daily"] = "old"
		case "consumed":
			r.ActualMicros = 1
		}
		if a.returnKeys(r, ReturnFence{}) != nil {
			t.Fatal(bad)
		}
	}
}
