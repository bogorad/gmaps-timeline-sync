package main

import (
	"strings"
	"testing"
	"time"
)

func TestStateRuleTwoRunsAndSettlingWindow(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-10 * 24 * time.Hour)
	makeSegment := func(id string, end time.Time) segmentRow {
		unix := end.Unix()
		return testRow(1, "MainPhone-1", id, unix-3600, unix, 3, pathBlob(unix-3600, unix, intPtr(0), []uint64{0}, false))
	}
	settledOne := now.Add(-72 * time.Hour)
	settledTwo := now.Add(-60 * time.Hour)
	rows := []segmentRow{
		makeSegment("before-start", start.Add(-time.Hour)),
		makeSegment("settled-one", settledOne),
		makeSegment("settled-two", settledTwo),
		makeSegment("unsettled", now.Add(-47*time.Hour)),
		makeSegment("newest", now.Add(-12*time.Hour)),
	}
	first, err := prepare(rows, stateFile{}, start, now)
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if len(first.Output) != 2 || first.Stats[1].New != 2 {
		t.Fatal("first run did not send exactly the settled new segments")
	}
	if first.State["1"].SentUntil != settledTwo.UTC().Format(time.RFC3339) {
		t.Fatal("sent_until did not advance to the newest sent segment")
	}
	if first.State["1"].LastRun != "2026-12-25" {
		t.Fatal("last_run is not the run date")
	}
	second, err := prepare(rows, first.State, start, now)
	if err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if len(second.Output) != 0 || second.Stats[1].New != 0 {
		t.Fatal("second run sent a segment again")
	}
	if second.State["1"].SentUntil != first.State["1"].SentUntil {
		t.Fatal("second run moved sent_until without a new segment")
	}
}

func TestAdvanceSentKeepsFractionalSeconds(t *testing.T) {
	value := databaseState{}
	current := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	end := current.Add(90*time.Minute + 123*time.Millisecond)
	advanceSent(&value, current, end)
	parsed, err := time.Parse(time.RFC3339, value.SentUntil)
	if err != nil || !parsed.Equal(end) {
		t.Fatal("sent_until did not preserve the segment end time")
	}
}

func TestContinuingVisitIsSentOnceWithFinalEnd(t *testing.T) {
	firstNow := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	start := firstNow.Add(-20 * 24 * time.Hour)
	provisionalEnd := firstNow.Add(-54 * time.Hour)
	firstRow := testRow(1, "MainPhone-1", "continuing-visit", provisionalEnd.Add(-time.Hour).Unix(), provisionalEnd.Unix(), 1, visitBlob(provisionalEnd.Add(-time.Hour).Unix(), provisionalEnd.Unix(), intPtr(0), false))

	first, err := prepare([]segmentRow{firstRow}, stateFile{}, start, firstNow)
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if len(first.Output) != 0 || first.Stats[1].New != 0 {
		t.Fatal("a visit was sent before the backup was 48 hours old")
	}

	secondNow := firstNow.Add(24 * time.Hour)
	finalEnd := provisionalEnd.Add(24 * time.Hour)
	newerEnd := secondNow.Add(-6 * time.Hour)
	rows := []segmentRow{
		testRow(1, "MainPhone-1", "continuing-visit", finalEnd.Add(-2*time.Hour).Unix(), finalEnd.Unix(), 1, visitBlob(finalEnd.Add(-2*time.Hour).Unix(), finalEnd.Unix(), intPtr(0), false)),
		testRow(1, "MainPhone-1", "newer-segment", newerEnd.Add(-time.Hour).Unix(), newerEnd.Unix(), 3, pathBlob(newerEnd.Add(-time.Hour).Unix(), newerEnd.Unix(), intPtr(0), []uint64{0}, false)),
	}
	second, err := prepare(rows, first.State, start, secondNow)
	if err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if len(second.Output) != 1 || second.Stats[1].New != 1 {
		t.Fatal("continuing visit was not sent exactly once")
	}
	expectedEnd := formatSourceTime(sourceTime(finalEnd.Unix(), 0, 0))
	if second.Output[0]["endTime"] != expectedEnd {
		t.Fatal("continuing visit was not sent with its final end")
	}
	if second.State["1"].SentUntil != finalEnd.UTC().Format(time.RFC3339) {
		t.Fatal("continuing visit did not advance sent_until to its final end")
	}

	third, err := prepare(rows, second.State, start, secondNow)
	if err != nil {
		t.Fatalf("third run failed: %v", err)
	}
	if len(third.Output) != 0 {
		t.Fatal("continuing visit was sent again")
	}
}

func TestRetiredPhoneDataIsSentAfter14Days(t *testing.T) {
	newestEnd := time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC)
	olderEnd := newestEnd.Add(-2 * time.Hour)
	start := newestEnd.Add(-10 * 24 * time.Hour)
	rows := []segmentRow{
		testRow(1, "OtherPhone", "retired-older", olderEnd.Add(-time.Hour).Unix(), olderEnd.Unix(), 3, pathBlob(olderEnd.Add(-time.Hour).Unix(), olderEnd.Unix(), intPtr(0), []uint64{0}, false)),
		testRow(1, "OtherPhone", "retired-newest", newestEnd.Add(-time.Hour).Unix(), newestEnd.Unix(), 3, pathBlob(newestEnd.Add(-time.Hour).Unix(), newestEnd.Unix(), intPtr(0), []uint64{0}, false)),
	}
	earlyNow := newestEnd.Add(13 * 24 * time.Hour)
	early, err := prepare(rows, stateFile{}, start, earlyNow)
	if err != nil {
		t.Fatalf("early run failed: %v", err)
	}
	if len(early.Output) != 0 {
		t.Fatal("retired phone data was sent before 14 days")
	}
	lateNow := newestEnd.Add(14 * 24 * time.Hour)
	late, err := prepare(rows, early.State, start, lateNow)
	if err != nil {
		t.Fatalf("late run failed: %v", err)
	}
	if len(late.Output) != 2 || late.Stats[1].New != 2 {
		t.Fatal("retired phone data was not sent after 14 days")
	}
	if late.State["1"].SentUntil != newestEnd.UTC().Format(time.RFC3339) {
		t.Fatal("retired phone sent_until did not reach its newest segment")
	}
}

func TestHeldSegmentsDoNotMoveSentUntilAndReleaseAfter14Days(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-20 * 24 * time.Hour)
	mainEnd := now.Add(-5 * 24 * time.Hour).Unix()
	otherEnd := now.Add(-4 * 24 * time.Hour).Unix()
	anchorEnd := now.Add(-24 * time.Hour).Unix()
	mainRow := testRow(1, "MainPhone-1", "main", mainEnd-3600, mainEnd, 3, pathBlob(mainEnd-3600, mainEnd, intPtr(0), []uint64{0}, false))
	otherRow := testRow(2, "OtherPhone", "other", otherEnd-3600, otherEnd, 3, pathBlob(otherEnd-3600, otherEnd, intPtr(0), []uint64{0}, false))
	anchorRow := testRow(2, "OtherPhone", "anchor", anchorEnd-3600, anchorEnd, 3, pathBlob(anchorEnd-3600, anchorEnd, intPtr(0), []uint64{0}, false))
	first, err := prepare([]segmentRow{mainRow, otherRow, anchorRow}, stateFile{}, start, now)
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if first.Stats[2].Held != 1 || first.Stats[2].New != 0 {
		t.Fatal("newer other-device segment was not held")
	}
	if first.State["2"].SentUntil != start.UTC().Format(time.RFC3339) {
		t.Fatal("sent_until moved past a held segment")
	}
	releasedAt := time.Unix(otherEnd, 0).UTC().Add(14 * 24 * time.Hour)
	second, err := prepare([]segmentRow{mainRow, otherRow, anchorRow}, first.State, start, releasedAt)
	if err != nil {
		t.Fatalf("release run failed: %v", err)
	}
	if len(second.Output) != 2 || second.Stats[2].New != 1 || second.Stats[2].Held != 0 {
		t.Fatal("held segment was not released after 14 days")
	}
	if second.State["2"].SentUntil != time.Unix(otherEnd, 0).UTC().Format(time.RFC3339) {
		t.Fatal("released segment did not advance sent_until")
	}
}

func TestEqualEndSegmentsAreAllSent(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-30 * 24 * time.Hour)
	base := now.Add(-20 * 24 * time.Hour)
	row := func(id string, segmentType int, blob []byte) segmentRow {
		return testRow(1, "MainPhone-1", id, base.Add(-time.Hour).Unix(), base.Unix(), segmentType, blob)
	}
	visit := row("visit", 1, visitBlob(base.Add(-time.Hour).Unix(), base.Unix(), intPtr(0), false))
	path := row("path", 3, pathBlob(base.Add(-time.Hour).Unix(), base.Unix(), intPtr(0), []uint64{0}, false))

	for _, test := range []struct {
		name string
		rows []segmentRow
	}{
		{name: "two visits", rows: []segmentRow{visit, row("second-visit", 1, visitBlob(base.Add(-time.Hour).Unix(), base.Unix(), intPtr(0), false))}},
		{name: "visit and path", rows: []segmentRow{visit, path}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := prepare(test.rows, stateFile{}, start, now)
			if err != nil {
				t.Fatalf("prepare failed: %v", err)
			}
			if len(result.Output) != 2 || result.Stats[1].New != 2 {
				t.Fatal("segments with equal end times were not both sent")
			}
			if result.State["1"].SentUntil != base.UTC().Format(time.RFC3339) {
				t.Fatal("equal-end segments did not advance sent_until to their end")
			}
		})
	}
}

func TestOtherDevicePathIsCutAroundMainDeviceTime(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-30 * 24 * time.Hour)
	base := now.Add(-20 * 24 * time.Hour).Unix()
	mainRow := testRow(1, "MainPhone-1", "main-visit", base+600, base+3000, 1, visitBlob(base+600, base+3000, intPtr(0), false))
	otherVisit := testRow(2, "OtherPhone", "other-visit", base+1800, base+2100, 1, visitBlob(base+1800, base+2100, intPtr(0), false))
	otherPath := testRow(2, "OtherPhone", "other-path", base, base+3000, 3, pathBlob(base, base+3000, intPtr(0), []uint64{0, 20, 40, 50}, false))
	result, err := prepare([]segmentRow{mainRow, otherVisit, otherPath}, stateFile{}, start, now)
	if err != nil {
		t.Fatalf("prepare failed: %v", err)
	}
	if len(result.Output) != 2 || result.Stats[2].New != 1 {
		t.Fatal("other-device segment count is wrong")
	}
	visits := 0
	var path []map[string]any
	for _, output := range result.Output {
		if _, ok := output["visit"]; ok {
			visits++
		}
		if value, ok := output["timelinePath"].([]map[string]any); ok {
			path = value
		}
	}
	if visits != 1 {
		t.Fatal("overlapping other-device visit was not left out")
	}
	if len(path) != 2 {
		t.Fatal("other-device path was not cut around the main interval")
	}
	if path[0]["durationMinutesOffsetFromStartTime"] != "0" || path[1]["durationMinutesOffsetFromStartTime"] != "50" {
		t.Fatal("wrong path points survived the cut")
	}
}

func TestRestoredPhoneSegmentIsSentOnce(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-30 * 24 * time.Hour)
	end := now.Add(-20 * 24 * time.Hour).Unix()
	rowMain := testRow(1, "MainPhone-1", "restored", end-60, end, 3, pathBlob(end-60, end, intPtr(0), []uint64{0}, false))
	rowOther := testRow(2, "OtherPhone", "restored", end-60, end, 3, pathBlob(end-60, end, intPtr(0), []uint64{0}, false))
	first, err := prepare([]segmentRow{rowMain, rowOther}, stateFile{}, start, now)
	if err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	if len(first.Output) != 1 || first.Stats[1].New != 1 || first.Stats[2].New != 0 {
		t.Fatal("restored segment was not sent exactly once")
	}
	if first.State["1"].SentUntil != time.Unix(end, 0).UTC().Format(time.RFC3339) ||
		first.State["2"].SentUntil != time.Unix(end, 0).UTC().Format(time.RFC3339) {
		t.Fatal("both databases were not marked past the restored segment")
	}
	second, err := prepare([]segmentRow{rowMain, rowOther}, first.State, start, now)
	if err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if len(second.Output) != 0 {
		t.Fatal("restored segment was sent again on the next run")
	}
	onlyMain := stateFile{"1": first.State["1"]}
	third, err := prepare([]segmentRow{rowMain, rowOther}, onlyMain, start, now)
	if err != nil {
		t.Fatalf("new-phone run failed: %v", err)
	}
	if len(third.Output) != 0 {
		t.Fatal("restored segment was sent from a database already past its end")
	}
	if third.State["2"].SentUntil != time.Unix(end, 0).UTC().Format(time.RFC3339) {
		t.Fatal("new restored database did not advance past the duplicate")
	}
}

func TestSegmentsWithoutCoordinatesAreLeftOutButSkippedInState(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-30 * 24 * time.Hour)
	base := now.Add(-20 * 24 * time.Hour)
	rows := []segmentRow{
		testRow(1, "MainPhone-1", "valid-visit", base.Add(-time.Hour).Unix(), base.Unix(), 1, visitBlob(base.Add(-time.Hour).Unix(), base.Unix(), intPtr(0), false)),
		testRow(1, "MainPhone-1", "missing-place", base.Add(59*time.Minute).Unix(), base.Add(time.Hour).Unix(), 1, visitBlobWithoutPlace(base.Add(59*time.Minute).Unix(), base.Add(time.Hour).Unix(), intPtr(0))),
		testRow(1, "MainPhone-1", "missing-endpoints", base.Add(119*time.Minute).Unix(), base.Add(2*time.Hour).Unix(), 2, activityBlobWithoutEndpoints(base.Add(119*time.Minute).Unix(), base.Add(2*time.Hour).Unix(), intPtr(0))),
		testRow(1, "MainPhone-1", "empty-path", base.Add(179*time.Minute).Unix(), base.Add(3*time.Hour).Unix(), 3, pathBlob(base.Add(179*time.Minute).Unix(), base.Add(3*time.Hour).Unix(), intPtr(0), []uint64{}, false)),
	}
	result, err := prepare(rows, stateFile{}, start, now)
	if err != nil {
		t.Fatalf("prepare failed: %v", err)
	}
	if len(result.Output) != 1 || result.Stats[1].New != 1 {
		t.Fatal("segments without coordinates were written")
	}
	if result.Output[0]["visit"] == nil {
		t.Fatal("the usable visit was not written")
	}
	if result.State["1"].SentUntil != base.Add(3*time.Hour).UTC().Format(time.RFC3339) {
		t.Fatal("sent_until did not move past segments without coordinates")
	}
}

func TestMissingBlockIsWarningOnFirstRunAndErrorWhenKnown(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	start := now.Add(-10 * 24 * time.Hour)
	blockRow := func(id string, end time.Time) segmentRow {
		startUnix := end.Add(-time.Hour).Unix()
		return testRow(1, "MainPhone-1", id, startUnix, end.Unix(), 3, pathBlob(startUnix, end.Unix(), intPtr(0), []uint64{0}, false))
	}

	oldResult := syncResult{Blocks: map[uint64]map[int64]bool{}}
	if err := collectElement(testElement(1, 0, "MainPhone-1", []segmentRow{blockRow("block0", start.Add(-2*time.Hour))}, nil, false), nil, &oldResult); err != nil {
		t.Fatalf("cannot collect block 0: %v", err)
	}
	if err := collectElement(testElement(1, 2, "MainPhone-1", []segmentRow{blockRow("block2", start.Add(-time.Hour))}, nil, false), nil, &oldResult); err != nil {
		t.Fatalf("cannot collect block 2: %v", err)
	}
	if len(oldResult.Snapshots) != 2 || len(oldResult.Snapshots[1].Rows) != 1 || oldResult.Snapshots[1].Rows[0].Block != 2 {
		t.Fatal("element block was not saved on its rows")
	}
	warnings, err := checkMissingBlocks(oldResult.Blocks, oldResult.Snapshots, stateFile{}, start)
	if err != nil || warnings != 1 {
		t.Fatal("old hole on the first run was not a warning")
	}

	threshold := now.Add(-5 * 24 * time.Hour)
	newResult := syncResult{Blocks: map[uint64]map[int64]bool{}}
	if err := collectElement(testElement(1, 0, "MainPhone-1", []segmentRow{blockRow("known-old", threshold.Add(-2*time.Hour))}, nil, false), nil, &newResult); err != nil {
		t.Fatalf("cannot collect new block 0: %v", err)
	}
	if err := collectElement(testElement(1, 2, "MainPhone-1", []segmentRow{blockRow("known-new", threshold.Add(2*time.Hour))}, nil, false), nil, &newResult); err != nil {
		t.Fatalf("cannot collect new block 2: %v", err)
	}
	newState := stateFile{"1": {Model: "MainPhone-1", SentUntil: threshold.Format(time.RFC3339)}}
	if _, err := checkMissingBlocks(newResult.Blocks, newResult.Snapshots, newState, start); err == nil || !strings.Contains(err.Error(), "missing newer block") {
		t.Fatal("new hole in a known database was not an error")
	}
}

func TestNewPhoneDoesNotSendRestoredDataAgain(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	end := now.Add(-72 * time.Hour).Unix()
	blob := pathBlob(end-60, end, intPtr(0), []uint64{0}, false)
	old := testRow(1, "OldPhone", "restored", end-60, end, 3, blob)
	// Google no longer sends the old phone; only the archive knows it.
	copied := testRow(2, "NewPhone", "restored", end-60, end, 3, blob)
	state := stateFile{"1": {SentUntil: time.Unix(end, 0).UTC().Format(time.RFC3339)}}
	result, err := prepareSegments([]segmentRow{copied}, []segmentRow{old, copied}, state, time.Time{}, now, 48*time.Hour, nil)
	if err != nil || len(result.Output) != 0 {
		t.Fatal("a restored entry was sent again", err, len(result.Output))
	}
}

func TestMissingBlockWithoutStartIsOnlyAWarning(t *testing.T) {
	blocks := map[uint64]map[int64]bool{1: {0: true, 2: true}}
	warnings, err := checkMissingBlocks(blocks, nil, stateFile{}, time.Time{})
	if err != nil || warnings != 1 {
		t.Fatal("a first run of all data must not fail on an old gap", warnings, err)
	}
}
