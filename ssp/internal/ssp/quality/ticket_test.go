package quality

import (
	"context"
	"github.com/songfei1983/open-ads/identity/rbac"
	"testing"
	"time"
)

func TestReviewTicket(t *testing.T) {
	subject := TicketSubject{Scope{Ref{1}, Ref{2}}, Ref{3}, Ref{4}, Ref{5}, Ref{6}, 1, 2}
	reviewer := rbac.Principal{Tenant: rbac.ID{1}, Actor: rbac.ID{7}, Organization: rbac.ID{4}, Kind: "advertiser", Membership: rbac.ID{8}, Epoch: 1, ReadGrant: rbac.Binding{Role: "reviewer", Scope: "advertiser", Target: rbac.ID{4}}}
	media := rbac.Principal{Tenant: rbac.ID{1}, Actor: rbac.ID{9}, Organization: rbac.ID{3}, Kind: "publisher", Membership: rbac.ID{10}, Epoch: 1, ReadGrant: rbac.Binding{Role: "publisher_operator", Scope: "publisher", Target: rbac.ID{3}}}
	actor := reviewer
	permitted := false
	ticket := NewTicket(subject, func(_ context.Context, s TicketSubject, to Stage) (rbac.Principal, string) {
		if !permitted || s != subject {
			return actor, ""
		}
		return actor, map[Stage]string{Decided: "quality.ticket.decide", Appealed: "quality.ticket.appeal", Closed: "quality.ticket.close"}[to]
	})
	at := time.Now().UTC()
	decide := Transition{1, Decided, Block, Ref{11}, Ref{12}}
	appeal := Transition{2, Appealed, Review, Ref{13}, Ref{14}}
	closeCase := Transition{3, Closed, Allow, Ref{15}, Ref{16}}
	check := receiptCheck(t, ticket, at)
	check(decide, false)
	permitted = true
	actor.Tenant = rbac.ID{2}
	check(decide, false)
	actor = reviewer
	actor.Service = true
	check(decide, false)
	actor = reviewer
	actor.ReadGrant.Role = "finance"
	check(decide, false)
	actor = reviewer
	check(appeal, false)
	check(decide, true)
	check(decide, true)
	permitted = false
	check(decide, false)
	permitted = true
	bad := decide
	bad.Result = Allow
	check(bad, false)
	check(appeal, false)
	actor = media
	actor.Organization = rbac.ID{21}
	check(appeal, false)
	actor = media
	actor.Actor = reviewer.Actor
	check(appeal, false)
	actor = media
	bad = appeal
	bad.Version = 1
	check(bad, false)
	check(appeal, true)
	check(closeCase, false)
	actor = reviewer
	check(closeCase, false)
	actor.Actor = rbac.ID{17}
	concurrentClose(t, ticket, closeCase, at)
	if ticket.version != 4 || ticket.subject != subject || ticket.history[0].Command != decide || ticket.history[1].Actor != media.Actor || ticket.history[2].Actor != actor.Actor {
		t.Fatal("audit")
	}
	actor = reviewer
	check(decide, true)
}

func concurrentClose(t *testing.T, ticket *ticket, closeCase Transition, at time.Time) {
	t.Helper()
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		cmd := closeCase
		cmd.Key[1] = byte(i)
		go func() { _, err := ticket.Apply(t.Context(), cmd, at); results <- err }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal("expected single winner")
	}

}
func receiptCheck(t *testing.T, ticket *ticket, at time.Time) func(Transition, bool) {
	t.Helper()
	return func(cmd Transition, ok bool) {
		t.Helper()
		got, err := ticket.Apply(t.Context(), cmd, at)
		if ok != (err == nil) || ok && got != cmd.Version+1 || !ok && got != 0 {
			t.Fatalf("step %v version %d error %v", cmd, got, err)
		}
	}

}
func TestMalformedTicket(t *testing.T) {
	if NewTicket(TicketSubject{}, nil) != nil {
		t.Fatal("invalid ticket")
	}
	for _, cmd := range []Transition{{}, {Key: Ref{1}, Evidence: Ref{2}, To: Pending}} {
		if cmd.valid() {
			t.Fatal("invalid transition")
		}
	}
	var absent *ticket
	if _, err := absent.Apply(t.Context(), Transition{}, time.Now()); err == nil {
		t.Fatal("missing ticket")
	}
}

func TestTicketActionIsolation(t *testing.T) {
	s := TicketSubject{Scope{Ref{1}, Ref{2}}, Ref{3}, Ref{4}, Ref{5}, Ref{6}, 1, 2}
	p := rbac.Principal{Tenant: rbac.ID{1}, Actor: rbac.ID{9}, Organization: rbac.ID{3}, Kind: "publisher", Membership: rbac.ID{10}, Epoch: 1, ReadGrant: rbac.Binding{Role: "publisher_operator", Scope: "publisher", Target: rbac.ID{3}}}
	const appeal = "quality.ticket.appeal"
	if !s.eligible(p, Appealed, appeal) || s.eligible(p, Appealed, "inventory.read") || s.eligible(p, Appealed, "quality.ticket.close") {
		t.Fatal("action mismatch")
	}
	if rbac.Eligible(p, p.ReadGrant, "publisher", p.Organization, appeal) {
		t.Fatal("default grant expanded")
	}
	other := p
	other.Tenant[0]++
	if s.eligible(other, Appealed, appeal) {
		t.Fatal("tenant")
	}
	other = p
	other.ReadGrant.Target[0]++
	if s.eligible(other, Appealed, appeal) {
		t.Fatal("target")
	}
	p.Service = true
	if s.eligible(p, Appealed, appeal) {
		t.Fatal("service")
	}
}
