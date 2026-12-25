package main

import (
	"slices"
	"sort"
	"time"
)

// An account has many thousand entries. Code that looks for the entries of a
// time uses these sorted lists and not a loop over all entries.

// timeIndex finds the items whose time is in a window.
type timeIndex struct {
	times []time.Time // sorted
	items []int       // items[i] is the item with times[i]
}

func newTimeIndex(times []time.Time) timeIndex {
	items := make([]int, len(times))
	for i := range items {
		items[i] = i
	}
	sort.SliceStable(items, func(i, j int) bool { return times[items[i]].Before(times[items[j]]) })
	sorted := make([]time.Time, len(times))
	for i, item := range items {
		sorted[i] = times[item]
	}
	return timeIndex{sorted, items}
}

// firstFrom is the position of the first time at or after at.
func (index timeIndex) firstFrom(at time.Time) int {
	return sort.Search(len(index.times), func(i int) bool { return !index.times[i].Before(at) })
}

// firstAfter is the position of the first time after at.
func (index timeIndex) firstAfter(at time.Time) int {
	return sort.Search(len(index.times), func(i int) bool { return index.times[i].After(at) })
}

// within gives the items with start <= time <= end, in their first order.
func (index timeIndex) within(start, end time.Time) []int {
	low, high := index.firstFrom(start), index.firstAfter(end)
	if high <= low {
		return nil
	}
	items := slices.Clone(index.items[low:high])
	slices.Sort(items)
	return items
}

// intervals answers whether a time is inside one of many time ranges.
type intervals struct {
	starts timeIndex
	ends   []time.Time // ends[i] is the latest end of the first i+1 starts
}

type span struct{ start, end time.Time }

func newIntervals(spans []span) intervals {
	starts := make([]time.Time, len(spans))
	for i, item := range spans {
		starts[i] = item.start
	}
	result := intervals{starts: newTimeIndex(starts), ends: make([]time.Time, len(spans))}
	latest := time.Time{}
	for i, item := range result.starts.items {
		if i == 0 || spans[item].end.After(latest) {
			latest = spans[item].end
		}
		result.ends[i] = latest
	}
	return result
}

// contains: a range has start <= at < end.
func (ranges intervals) contains(at time.Time) bool {
	count := ranges.starts.firstAfter(at)
	return count > 0 && ranges.ends[count-1].After(at)
}

// overlaps: a range shares time with start..end.
func (ranges intervals) overlaps(start, end time.Time) bool {
	count := ranges.starts.firstFrom(end)
	return count > 0 && ranges.ends[count-1].After(start)
}

// union joins spans that overlap or touch; the result is sorted.
func union(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return a.start.Compare(b.start) })
	joined := spans[:0]
	for _, item := range spans {
		last := len(joined) - 1
		switch {
		case last < 0 || item.start.After(joined[last].end):
			joined = append(joined, item)
		case item.end.After(joined[last].end):
			joined[last].end = item.end
		}
	}
	return joined
}

// replaces tells whether the joined spans cover at least half of start..end.
// Touching is not enough. A time without length must be inside a span.
func replaces(joined []span, start, end time.Time) bool {
	first := sort.Search(len(joined), func(i int) bool { return joined[i].end.After(start) })
	covered := time.Duration(0)
	for _, item := range joined[first:] {
		if start.Equal(end) {
			return item.start.Before(start)
		}
		if !item.start.Before(end) {
			break
		}
		from, to := item.start, item.end
		if start.After(from) {
			from = start
		}
		if end.Before(to) {
			to = end
		}
		covered += to.Sub(from)
	}
	return covered > 0 && 2*covered >= end.Sub(start)
}
