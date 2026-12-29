//go:build consentlive && reportlive

package consent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckpointReplay(t *testing.T) {
	for _, action := range []Action{EraseMetrics, RevokeExport} {
		k := TaskKey{"fixture-a", strings.Repeat("a", 64), strings.Repeat("b", 64), 2, action}
		pending, err := NewCheckpoint(k)
		if err != nil || pending.State != "pending" {
			t.Fatal("missing pending")
		}
		data, err := json.Marshal(pending)
		var restored Checkpoint
		if err != nil || json.Unmarshal(data, &restored) != nil || restored != pending {
			t.Fatal("checkpoint roundtrip")
		}
		if got, err := restored.Apply(k, Unknown); err != nil || got != pending {
			t.Fatal("ambiguous result advanced")
		}
		done, err := restored.Apply(k, Verified)
		if err != nil || done.State != "confirmed" {
			t.Fatal("not confirmed")
		}
		for _, result := range []Outcome{Verified, Unknown} {
			if got, err := done.Apply(k, result); err != nil || got != done {
				t.Fatal("terminal state changed")
			}
		}
	}
}

func TestCheckpointIsolation(t *testing.T) {
	k := TaskKey{"fixture-a", strings.Repeat("a", 64), strings.Repeat("b", 64), 2, EraseMetrics}
	p, err := NewCheckpoint(k)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*TaskKey){
		func(x *TaskKey) { x.Tenant = "fixture-b" }, func(x *TaskKey) { x.SubjectRef = x.Scope },
		func(x *TaskKey) { x.Scope = x.SubjectRef }, func(x *TaskKey) { x.DenyEpoch-- },
		func(x *TaskKey) { x.DenyEpoch++ }, func(x *TaskKey) { x.Action = RevokeExport },
	} {
		other := k
		mutate(&other)
		if got, err := p.Apply(other, Verified); err == nil || got != p {
			t.Fatal("foreign receipt accepted")
		}
	}
	if got, err := p.Apply(k, Outcome("timeout")); err == nil || got != p {
		t.Fatal("invalid outcome")
	}
	p.State = "invalid"
	if _, err := p.Apply(k, Verified); err == nil {
		t.Fatal("corrupt state")
	}
}

func TestCheckpointInvalid(t *testing.T) {
	k := TaskKey{"fixture-a", strings.Repeat("a", 64), strings.Repeat("b", 64), 2, EraseMetrics}
	for _, mutate := range []func(*TaskKey){
		func(x *TaskKey) { x.Tenant = "" }, func(x *TaskKey) { x.SubjectRef = "bad" },
		func(x *TaskKey) { x.Scope = "raw" }, func(x *TaskKey) { x.DenyEpoch = 0 },
		func(x *TaskKey) { x.Action = "delete_ledger" }, func(x *TaskKey) { x.Action = "delete_audit" },
	} {
		bad := k
		mutate(&bad)
		if _, err := NewCheckpoint(bad); err == nil {
			t.Fatal("invalid task")
		}
		if _, err := (Checkpoint{Key: bad, State: "pending"}).Apply(bad, Verified); err == nil {
			t.Fatal("invalid persisted task")
		}
	}
}
