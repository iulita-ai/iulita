package diagnostics

import "sort"

type aggregateKey struct {
	family   Family
	category Category
}

// AggregateCount is process-only evidence for an event lacking owner authority.
// Its labels come from closed enums; it carries no caller, route or resource ID.
type AggregateCount struct {
	Family   Family   `json:"family"`
	Category Category `json:"category"`
	Count    uint64   `json:"count"`
}

// ObserveAggregate records a finite denial/failure counter without personal history.
func (s *Service) ObserveAggregate(family Family, category Category) bool {
	if !s.ObserveEnabled() || !families[family] || !categories[category] {
		return false
	}
	s.aggregateMu.Lock()
	defer s.aggregateMu.Unlock()
	if s.aggregates == nil {
		s.aggregates = map[aggregateKey]uint64{}
	}
	s.aggregates[aggregateKey{family, category}]++
	return true
}

func (s *Service) aggregateSnapshot() []AggregateCount {
	s.aggregateMu.Lock()
	defer s.aggregateMu.Unlock()
	items := make([]AggregateCount, 0, len(s.aggregates))
	for key, count := range s.aggregates {
		items = append(items, AggregateCount{Family: key.family, Category: key.category, Count: count})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Family != items[j].Family {
			return items[i].Family < items[j].Family
		}
		return items[i].Category < items[j].Category
	})
	return items
}
