package main

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// The sorted lists must give what a loop over all entries gives.
func TestSortedListsAgreeWithALoop(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	at := func() time.Time { return time.Unix(int64(random.IntN(200)), 0) }
	for range 300 {
		var segments []decodedSegment
		var spans []span
		var starts []time.Time
		for range random.IntN(12) {
			start := at()
			segments = append(segments, decodedSegment{Start: start, End: start.Add(time.Duration(random.IntN(40)) * time.Second)})
			starts = append(starts, start)
			spans = append(spans, span{start, segments[len(segments)-1].End})
		}
		ranges, index := newIntervals(spans), newTimeIndex(starts)
		from, to := at(), at()
		contains, overlaps, within := false, false, []int(nil)
		for i, segment := range segments {
			contains = contains || (!from.Before(segment.Start) && from.Before(segment.End))
			overlaps = overlaps || (from.Before(segment.End) && to.After(segment.Start))
			if !segment.Start.Before(from) && !segment.Start.After(to) {
				within = append(within, i)
			}
		}
		if ranges.contains(from) != contains || ranges.overlaps(from, to) != overlaps || !slices.Equal(index.within(from, to), within) {
			t.Fatalf("wrong answer for %v %v of %v", from.Unix(), to.Unix(), segments)
		}
	}
}
