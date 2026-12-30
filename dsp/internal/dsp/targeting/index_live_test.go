//go:build targetinglive

package targeting

import (
	"slices"
	"sync"
	"testing"
)

func TestIndexBinding(t *testing.T) {
	a := mustCompile(t, `{"version":1,"include.country":["US","JP"],"exclude.region":["JP-13"]}`)
	b := mustCompile(t, `{"version":1,"include.daypart":["Sun 00:00-12:00"],"zone":"UTC"}`)
	b.scope.Line[1]++
	key := Edition{scope.Tenant, "manifest-1"}
	q := Query{Edition: key, Opportunity: ID{4}, At: instant}
	checkInvalid(t, key, a)
	rules := []Policy{a, b}
	idx, err := Publish(key, rules)
	if err != nil {
		t.Fatal(err)
	}
	rules[0] = Policy{}
	calls := 0
	source := Source{
		Authorize: func(r Query, f []string) bool {
			if r != q || !slices.Equal(f, []string{"country", "region"}) {
				t.Fatal("scope")
			}
			f[0] = "bad"
			return true
		},
		Read: func(r Query, f []string) (Edition, Snapshot) {
			calls++
			if r != q || f[0] != "country" {
				t.Fatal("mutated")
			}
			return key, fixture().signals
		},
	}
	if got := idx.Match(q, source); !slices.Equal(got.Ranks, []int{0, 1}) || calls != 1 {
		t.Fatal(got)
	}
	for _, edit := range []func(*Query){func(r *Query) { r.Tenant[0]++ }, func(r *Query) { r.Manifest = "old" }, func(r *Query) { r.Opportunity = ID{} }} {
		other := q
		edit(&other)
		if len(idx.Match(other, source).Ranks) > 0 {
			t.Fatal("wrong binding")
		}
	}
	source.Authorize = func(Query, []string) bool { return false }
	if !slices.Equal(idx.Match(q, source).Ranks, []int{1}) || calls != 1 {
		t.Fatal("revocation")
	}
	testConcurrent(t, idx, q)
	stale := Source{Authorize: func(Query, []string) bool { return true }, Read: func(Query, []string) (Edition, Snapshot) { return Edition{}, fixture().signals }}
	if !slices.Equal(idx.Match(q, stale).Ranks, []int{1}) {
		t.Fatal("old snapshot accepted")
	}
}
func testConcurrent(t *testing.T, idx *Index, q Query) {
	t.Helper()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			result := idx.Match(q, Source{})
			if !slices.Equal(result.Ranks, []int{1}) {
				t.Error("concurrent")
			}
			result.Ranks[0] = 9
		})
	}
	wg.Wait()
}

func checkInvalid(t *testing.T, key Edition, a Policy) {
	t.Helper()
	for _, bad := range [][]Policy{nil, {a, a}, {{}}, make([]Policy, 10001)} {
		if _, err := Publish(key, bad); err == nil {
			t.Fatal("invalid publication")
		}
	}
	wrong := a
	wrong.scope.Tenant[1]++
	if _, err := Publish(key, []Policy{wrong}); err == nil {
		t.Fatal("foreign line")
	}
}
