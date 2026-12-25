package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// maxSettle: an entry that is older than this always goes out.
const maxSettle = 14 * 24 * time.Hour

type databaseState struct {
	Model     string `json:"model"`
	SentUntil string `json:"sent_until"`
	LastRun   string `json:"last_run"`
}

type stateFile map[string]databaseState

type runStats struct {
	Model  string
	Total  int
	Newest time.Time
	New    int
	Held   int
}

type runResult struct {
	Output []map[string]any
	State  stateFile
	Stats  map[uint64]*runStats
	Newest time.Time
}

func loadState(path string) (stateFile, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return stateFile{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read state")
	}
	var state stateFile
	if err := json.Unmarshal(data, &state); err != nil || state == nil {
		return nil, fmt.Errorf("state is not valid JSON")
	}
	for _, value := range state {
		if value.SentUntil == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339, value.SentUntil); err != nil {
			return nil, fmt.Errorf("state has an invalid sent_until")
		}
	}
	return state, nil
}

// checkMissingBlocks fails when a block that should hold new data is absent.
// Without a time limit (a first run of all data) a gap is only a warning.
func checkMissingBlocks(blocks map[uint64]map[int64]bool, snapshots []snapshot, state stateFile, start time.Time) (int, error) {
	thresholds := map[uint64]time.Time{}
	thresholdFor := func(databaseID uint64) time.Time {
		if value, ok := thresholds[databaseID]; ok {
			return value
		}
		threshold := start.UTC()
		if saved, ok := state[strconv.FormatUint(databaseID, 10)]; ok && saved.SentUntil != "" {
			parsed, _ := time.Parse(time.RFC3339, saved.SentUntil)
			threshold = parsed
		}
		thresholds[databaseID] = threshold
		return threshold
	}
	boundary := map[uint64]int64{}
	hasBoundary := map[uint64]bool{}
	for _, item := range snapshots {
		threshold := thresholdFor(item.DatabaseID)
		for _, row := range item.Rows {
			if row.Block < 0 {
				continue
			}
			if row.End == 0 || row.End > threshold.Unix() {
				continue
			}
			block := row.Block
			if !hasBoundary[item.DatabaseID] || block > boundary[item.DatabaseID] {
				boundary[item.DatabaseID] = block
				hasBoundary[item.DatabaseID] = true
			}
		}
	}
	warnings := 0
	for databaseID, present := range blocks {
		var low, high int64
		initialized := false
		for value := range present {
			if !initialized || value < low {
				low = value
			}
			if !initialized || value > high {
				high = value
			}
			initialized = true
		}
		if !initialized || high-low < 2 {
			continue
		}
		for block := low + 1; block < high; block++ {
			if present[block] {
				continue
			}
			if !thresholdFor(databaseID).IsZero() && (!hasBoundary[databaseID] || block > boundary[databaseID]) {
				return 0, fmt.Errorf("backup has a missing newer block")
			}
			warnings++
		}
	}
	return warnings, nil
}

func isMainDevice(model string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

// prepareSegments selects the new data of one run. rows is what Google sends
// now; archived also has what it sent before.
func prepareSegments(rows, archived []segmentRow, state stateFile, start, now time.Time, settle time.Duration, mainDevices []string) (runResult, error) {
	isMain := func(model string) bool { return isMainDevice(model, mainDevices) }
	if len(rows) == 0 {
		return runResult{}, fmt.Errorf("download contained zero segments")
	}
	decoded, _, err := decodeRows(rows)
	if err != nil {
		return runResult{}, err
	}
	result := runResult{State: stateFile{}, Stats: map[uint64]*runStats{}}
	newestByDatabase := map[uint64]time.Time{}
	for key, value := range state {
		result.State[key] = value
	}
	for _, segment := range decoded {
		stats := result.Stats[segment.DatabaseID]
		if stats == nil {
			stats = &runStats{Model: segment.Model}
			result.Stats[segment.DatabaseID] = stats
		}
		stats.Total++
		if segment.End.After(stats.Newest) {
			stats.Newest = segment.End
		}
		if segment.End.After(result.Newest) {
			result.Newest = segment.End
		}
		if segment.End.After(newestByDatabase[segment.DatabaseID]) {
			newestByDatabase[segment.DatabaseID] = segment.End
		}
		key := strconv.FormatUint(segment.DatabaseID, 10)
		value := result.State[key]
		if _, ok := result.State[key]; !ok || value.SentUntil == "" {
			value.SentUntil = start.UTC().Format(time.RFC3339Nano)
		}
		if segment.Model != "" {
			value.Model = segment.Model
		}
		result.State[key] = value
	}
	mainIntervals := make([]decodedSegment, 0)
	newestMain := time.Time{}
	for _, segment := range decoded {
		if isMain(segment.Model) {
			mainIntervals = append(mainIntervals, segment)
			if segment.End.After(newestMain) {
				newestMain = segment.End
			}
		}
	}
	mainSpans := make([]span, len(mainIntervals))
	for i, segment := range mainIntervals {
		mainSpans[i] = span{segment.Start, segment.End}
	}
	mainTimes := newIntervals(mainSpans)
	holdCutoff := now.Add(-maxSettle)
	byDatabase := map[uint64][]int{}
	sentByDatabase := map[uint64]time.Time{}
	for index, segment := range decoded {
		byDatabase[segment.DatabaseID] = append(byDatabase[segment.DatabaseID], index)
	}
	for databaseID := range byDatabase {
		segments := byDatabase[databaseID]
		sort.SliceStable(segments, func(i, j int) bool {
			left := decoded[segments[i]]
			right := decoded[segments[j]]
			if left.End.Equal(right.End) {
				return left.Start.Before(right.Start)
			}
			return left.End.Before(right.End)
		})
		key := strconv.FormatUint(databaseID, 10)
		sent, _ := time.Parse(time.RFC3339, result.State[key].SentUntil)
		sentByDatabase[databaseID] = sent
	}
	settledByDatabase := map[uint64]time.Time{}
	minimumSettled := now.Add(-maxSettle)
	for databaseID, newest := range newestByDatabase {
		settled := now.Add(-settle)
		fromBackup := newest.Add(-settle)
		if fromBackup.Before(settled) {
			settled = fromBackup
		}
		if settled.Before(minimumSettled) {
			settled = minimumSettled
		}
		settledByDatabase[databaseID] = settled
	}
	byID := map[string][]int{}
	for index, segment := range decoded {
		key := segmentKey(index, segment)
		byID[key] = append(byID[key], index)
	}
	blocked := map[string]bool{}
	// The newest copy of an entry says whether it is deleted.
	newest := map[string]segmentRow{}
	for _, row := range rows {
		if old, ok := newest[row.SegmentID]; !ok || row.SnapshotTime > old.SnapshotTime {
			newest[row.SegmentID] = row
		}
	}
	for id, row := range newest {
		if rowIsDeleted(row) {
			blocked[id] = true
		}
	}
	// A new phone that restored a backup has the same entries under a new device
	// number. An entry that any device has passed is not new.
	for _, row := range archived {
		saved, ok := state[strconv.FormatUint(row.DatabaseID, 10)]
		if !ok || row.End == 0 {
			continue
		}
		if sent, err := time.Parse(time.RFC3339, saved.SentUntil); err == nil && row.End <= sent.Unix() {
			blocked[row.SegmentID] = true
		}
	}
	winners := map[string]int{}
	copyTimes := map[rowKey]int64{}
	for _, row := range rows {
		copyTimes[rowKey{row.DatabaseID, row.SegmentID}] = row.SnapshotTime
	}
	snapshotTimes := make([]int64, len(decoded))
	for i, segment := range decoded {
		snapshotTimes[i] = copyTimes[rowKey{segment.DatabaseID, segment.ID}]
	}
	for key, candidates := range byID {
		for _, index := range candidates {
			segment := decoded[index]
			if !segment.End.After(sentByDatabase[segment.DatabaseID]) {
				blocked[key] = true
				break
			}
		}
		if blocked[key] {
			continue
		}
		eligible := make([]int, 0, len(candidates))
		for _, index := range candidates {
			segment := decoded[index]
			if segment.End.After(settledByDatabase[segment.DatabaseID]) {
				continue
			}
			if !hasUsableCoordinates(segment) {
				continue
			}
			if len(mainDevices) > 0 && !isMain(segment.Model) && segment.End.After(newestMain) && segment.End.After(holdCutoff) {
				continue
			}
			eligible = append(eligible, index)
		}
		sort.SliceStable(eligible, func(i, j int) bool {
			left := decoded[eligible[i]]
			right := decoded[eligible[j]]
			leftMain := isMain(left.Model)
			rightMain := isMain(right.Model)
			if leftMain != rightMain {
				return leftMain
			}
			if a, b := snapshotTimes[eligible[i]], snapshotTimes[eligible[j]]; a != b {
				return a > b
			}
			if left.DatabaseID != right.DatabaseID {
				return left.DatabaseID < right.DatabaseID
			}
			return eligible[i] < eligible[j]
		})
		if len(eligible) > 0 {
			winners[key] = eligible[0]
		}
	}
	databaseIDs := make([]uint64, 0, len(byDatabase))
	for databaseID := range byDatabase {
		databaseIDs = append(databaseIDs, databaseID)
	}
	sort.Slice(databaseIDs, func(i, j int) bool { return databaseIDs[i] < databaseIDs[j] })
	for _, databaseID := range databaseIDs {
		key := strconv.FormatUint(databaseID, 10)
		value := result.State[key]
		sentAtStart := sentByDatabase[databaseID]
		currentSent := sentAtStart
		settled := settledByDatabase[databaseID]
		segments := byDatabase[databaseID]
		for position, index := range segments {
			segment := decoded[index]
			if !segment.End.After(sentAtStart) {
				continue
			}
			if segment.End.After(settled) {
				break
			}
			if len(mainDevices) > 0 && !isMain(segment.Model) && segment.End.After(newestMain) && segment.End.After(holdCutoff) {
				if stats := result.Stats[databaseID]; stats != nil {
					stats.Held += len(heldSegments(decoded, segments[position:], settled, newestMain, holdCutoff, isMain))
				}
				break
			}
			idKey := segmentKey(index, segment)
			winner, winnerOK := winners[idKey]
			if blocked[idKey] || !winnerOK || winner != index {
				currentSent = advanceSent(&value, currentSent, segment.End)
				continue
			}
			if !isMain(segment.Model) {
				if path, ok := segment.Output["timelinePath"].([]map[string]any); ok {
					filtered := filterPath(path, segment.PathTimes, mainTimes)
					if len(filtered) == 0 {
						currentSent = advanceSent(&value, currentSent, segment.End)
						continue
					}
					segment.Output["timelinePath"] = filtered
				} else if mainTimes.overlaps(segment.Start, segment.End) {
					currentSent = advanceSent(&value, currentSent, segment.End)
					continue
				}
			}
			result.Output = append(result.Output, segment.Output)
			if stats := result.Stats[databaseID]; stats != nil {
				stats.New++
			}
			currentSent = advanceSent(&value, currentSent, segment.End)
		}
		result.State[key] = value
	}
	for key, value := range result.State {
		value.LastRun = now.UTC().Format("2006-01-02")
		result.State[key] = value
	}
	return result, nil
}

func hasUsableCoordinates(segment decodedSegment) bool {
	switch {
	case segment.Output["visit"] != nil:
		visit, ok := segment.Output["visit"].(map[string]any)
		if !ok {
			return false
		}
		top, ok := visit["topCandidate"].(map[string]any)
		if !ok {
			return false
		}
		location, ok := top["placeLocation"].(map[string]any)
		if !ok {
			return false
		}
		value, ok := location["latLng"].(string)
		return ok && value != ""
	case segment.Output["activity"] != nil:
		activity, ok := segment.Output["activity"].(map[string]any)
		if !ok {
			return false
		}
		start, startOK := activity["start"].(map[string]any)
		end, endOK := activity["end"].(map[string]any)
		startValue, startValueOK := start["latLng"].(string)
		endValue, endValueOK := end["latLng"].(string)
		return startOK && endOK && startValueOK && endValueOK && startValue != "" && endValue != ""
	case segment.Output["timelinePath"] != nil:
		path, ok := segment.Output["timelinePath"].([]map[string]any)
		return ok && len(path) > 0
	default:
		return false
	}
}

func segmentKey(index int, segment decodedSegment) string {
	if segment.ID != "" {
		return segment.ID
	}
	return "\x00" + strconv.Itoa(index)
}

func advanceSent(value *databaseState, current, candidate time.Time) time.Time {
	if candidate.After(current) {
		value.SentUntil = candidate.UTC().Format(time.RFC3339Nano)
		return candidate
	}
	return current
}

// heldSegments counts the entries of another device that wait for the main one.
func heldSegments(decoded []decodedSegment, indexes []int, settled, newestMain, holdCutoff time.Time, isMain func(string) bool) []int {
	var held []int
	for _, index := range indexes {
		segment := decoded[index]
		if segment.End.After(settled) {
			break
		}
		if !isMain(segment.Model) && segment.End.After(newestMain) && segment.End.After(holdCutoff) {
			held = append(held, index)
		}
	}
	return held
}

func filterPath(path []map[string]any, times []time.Time, mains intervals) []map[string]any {
	filtered := make([]map[string]any, 0, len(path))
	for index, point := range path {
		if index < len(times) && mains.contains(times[index]) {
			continue
		}
		filtered = append(filtered, point)
	}
	return filtered
}
