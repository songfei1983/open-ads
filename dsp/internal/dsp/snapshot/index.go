package snapshot

import (
	"iter"
	"sort"
	"strings"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

// All postings contain ranks in descending CPM, ascending ID order.
type recallIndex struct {
	ids      []string
	domains  map[string][]int
	sizes    map[domain.BannerSize][]int
	segments map[string][]int
}

func buildIndex(m *Manifest) *recallIndex {
	idx := &recallIndex{ids: sortedKeys(m.LineItems), domains: make(map[string][]int), sizes: make(map[domain.BannerSize][]int), segments: make(map[string][]int)}
	sort.SliceStable(idx.ids, func(i, j int) bool {
		return m.LineItems[idx.ids[i]].BidCPMMicros > m.LineItems[idx.ids[j]].BidCPMMicros
	})
	for rank, id := range idx.ids {
		item := m.LineItems[id]
		domains := item.SiteDomains
		if len(domains) == 0 {
			domains = []string{item.SiteDomain}
		}
		for _, host := range domains {
			host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
			idx.domains[host] = append(idx.domains[host], rank)
		}
		sizes := item.BannerSizes
		if len(sizes) == 0 {
			sizes = []domain.BannerSize{{Width: item.BannerWidth, Height: item.BannerHeight}}
		}
		for _, size := range sizes {
			idx.sizes[size] = append(idx.sizes[size], rank)
		}
		if len(item.IncludeSegments) == 0 {
			idx.segments[""] = append(idx.segments[""], rank)
		}
		for _, seg := range item.IncludeSegments {
			idx.segments[seg] = append(idx.segments[seg], rank)
		}
	}
	return idx
}

// Candidate contains detached data for one line, without campaign siblings.
type Candidate struct {
	Item      domain.LineItem
	Campaign  domain.Campaign
	Creatives map[string]domain.Creative
}

// Recall traverses the smallest relevant posting union. The caller must still
// check every targeting condition, schedule and creative before reserving.
func Recall(version, host string, size domain.BannerSize, segments map[string]bool) iter.Seq[Candidate] {
	manifestStore.RLock()
	if version == "" {
		version = manifestStore.current
	}
	m := manifestStore.byVersion[version]
	manifestStore.RUnlock()
	return func(yield func(Candidate) bool) {
		if m == nil {
			return
		}
		idx := m.index
		// Domain and size unions need at most two lists. Larger segment
		// unions grow on demand without modifying the shared index.
		var scratch [2][]int
		lists := idx.postings(scratch[:0], host, size, segments)
		for {
			rank := nextRank(lists, len(idx.ids))
			if rank == len(idx.ids) {
				return
			}
			item := cloneLine(m.LineItems[idx.ids[rank]])
			campaign := m.Campaigns[item.CampaignID]
			campaign.LineItemIDs = nil
			campaign.EndsAt = cloneTime(campaign.EndsAt)
			creatives := make(map[string]domain.Creative, len(item.CreativeIDs))
			for _, id := range item.CreativeIDs {
				creatives[id] = m.Creatives[id]
			}
			if !yield(Candidate{item, campaign, creatives}) {
				return
			}
		}
	}
}

func (idx *recallIndex) postings(lists [][]int, host string, size domain.BannerSize, segments map[string]bool) [][]int {
	lists = append(lists, idx.domains[""])
	count := len(idx.domains[""])
	if host != "" {
		lists = append(lists, idx.domains[host])
		count += len(idx.domains[host])
	}

	wildcard := idx.sizes[domain.BannerSize{}]
	if n := len(wildcard) + len(idx.sizes[size]); n < count {
		lists = append(lists[:0], wildcard, idx.sizes[size])
		count = n
	}
	n := len(idx.segments[""])
	for seg := range segments {
		n += len(idx.segments[seg])
	}
	if n < count {
		lists = append(lists[:0], idx.segments[""])
		for seg := range segments {
			if set := idx.segments[seg]; len(set) > 0 {
				lists = append(lists, set)
			}
		}
	}
	return lists
}

func nextRank(lists [][]int, end int) int {
	rank := end
	for _, list := range lists {
		if len(list) > 0 && list[0] < rank {
			rank = list[0]
		}
	}
	if rank == end {
		return end
	}
	for i, list := range lists {
		for len(list) > 0 && list[0] == rank {
			list = list[1:]
		}
		lists[i] = list
	}
	return rank
}
