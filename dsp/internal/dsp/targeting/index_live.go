//go:build targetinglive

package targeting

import (
	"math/bits"
	"slices"
	"strings"
	"time"
)

// Edition identifies one immutable tenant manifest including its policy revisions.
type Edition struct {
	Tenant   ID
	Manifest string
}
type Query struct {
	Edition
	Opportunity ID
	At          time.Time
}

// Source is a trusted local adapter. Authorization covers the entire edition
// and the exact field union. Partial grants must fail closed.
type Source struct {
	Authorize func(Query, []string) bool
	Read      func(Query, []string) (Edition, Snapshot)
}

type Index struct {
	edition    Edition
	ordered    []Policy
	fields     []string
	dimensions map[string]*posting
}
type posting struct {
	restricted, positive []uint64
	allow, deny          map[string][]uint64
}
type Result struct {
	Recalled int
	Ranks    []int
}

// Publish preserves the caller's native snapshot ranks. No hot-path mutation.
func Publish(key Edition, ordered []Policy) (*Index, error) {
	if key.Manifest == "" || len(ordered) == 0 || len(ordered) > 10000 {
		return nil, ErrPolicy
	}
	x := &Index{edition: key, ordered: slices.Clone(ordered), dimensions: map[string]*posting{}}
	seen := make(map[ID]bool, len(ordered))
	for rank, p := range ordered {
		if len(p.rules) == 0 || p.scope.Tenant != key.Tenant || seen[p.scope.Line] {
			return nil, ErrPolicy
		}
		seen[p.scope.Line] = true
		x.fields = append(x.fields, p.required()...)
		for rule, values := range p.rules {
			kind, dim, _ := strings.Cut(rule, ".")
			if dim != "daypart" {
				x.add(dim, kind, rank, values)
			}
		}
	}
	slices.Sort(x.fields)
	x.fields = slices.Compact(x.fields)
	return x, nil
}

func (x *Index) add(dim, kind string, rank int, values []string) {
	n := (len(x.ordered) + 63) / 64
	p := x.dimensions[dim]
	if p == nil {
		p = &posting{make([]uint64, n), make([]uint64, n), map[string][]uint64{}, map[string][]uint64{}}
		x.dimensions[dim] = p
	}
	word, bit := rank/64, uint64(1)<<(rank%64)
	p.restricted[word] |= bit
	lists := p.deny
	if kind == "include" {
		p.positive[word] |= bit
		lists = p.allow
	}
	for _, v := range values {
		if lists[v] == nil {
			lists[v] = make([]uint64, n)
		}
		lists[v][word] |= bit
	}
}

// Missing values also exclude rules with only a negative constraint.
func (p *posting) intersect(mask []uint64, v string) {
	allow, deny := p.allow[v], p.deny[v]
	for word := range mask {
		if v == "" {
			mask[word] &^= p.restricted[word]
			continue
		}
		keep := ^p.positive[word]
		if allow != nil {
			keep |= allow[word]
		}
		if deny != nil {
			keep &^= deny[word]
		}
		mask[word] &= keep
	}
}

func (x *Index) Match(q Query, source Source) Result {
	if x == nil || q.Edition != x.edition || q.At.IsZero() || q.Opportunity == (ID{}) {
		return Result{}
	}
	in := Input{Scope: Scope{Tenant: q.Tenant}, At: q.At, Opportunity: q.Opportunity}
	if len(x.fields) > 0 && source.Authorize != nil && source.Read != nil && source.Authorize(q, slices.Clone(x.fields)) {
		if edition, s := source.Read(q, slices.Clone(x.fields)); edition == q.Edition {
			in.signals = s
		}
	}
	n := len(x.ordered)
	mask := make([]uint64, (n+63)/64)
	for j := range mask {
		mask[j] = ^uint64(0)
	}
	mask[len(mask)-1] >>= len(mask)*64 - n
	for dim, p := range x.dimensions {
		p.intersect(mask, in.value(dim))
	}
	return x.refine(mask, in)
}

func (x *Index) refine(mask []uint64, in Input) Result {
	var result Result
	for j, word := range mask {
		for ; word != 0; word &= word - 1 {
			rank := j*64 + bits.TrailingZeros64(word)
			result.Recalled++
			p := x.ordered[rank]
			in.Scope = p.scope
			if p.Match(in) {
				result.Ranks = append(result.Ranks, rank)
			}
		}
	}
	return result
}
