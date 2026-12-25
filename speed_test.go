package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The size of a real account. No step may need time that grows with the square
// of it.
const (
	speedSegments   = 62_000
	speedActivities = 18_000
	speedPaths      = 20_000
	speedPoints     = 30 // of each path: 600,000 points
	speedTrips      = 120
	speedPlaces     = 3_000
	speedLimit      = 20 * time.Second
)

var speedStart = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// speedRows gives one entry for each 10 minutes, with the kinds mixed. Paths
// have no UTC offset, as in the store.
func speedRows() []segmentRow {
	points := make([]uint64, speedPoints)
	for i := range points {
		points[i] = uint64(i % 10)
	}
	rows := make([]segmentRow, 0, speedSegments)
	for i := range speedSegments {
		start := speedStart.Unix() + int64(i)*600
		end := start + 599
		kind, blob := 1, []byte(nil)
		switch mixed := i * 7919 % speedSegments; {
		case mixed < speedActivities:
			kind, blob = 2, activityBlob(start, end, intPtr(60))
		case mixed < speedActivities+speedPaths:
			kind, blob = 3, pathBlob(start, end, nil, points, false)
		case mixed < speedActivities+speedPaths+speedTrips:
			// A trip of three days.
			end = start + 3*86400
			kind, blob = 4, addOffset(append(fieldBytes(1, timestampBytes(start, 0)), fieldBytes(2, timestampBytes(end, 0))...), intPtr(60))
		default:
			blob = placeVisit(uint64(i%speedPlaces), 0).Blob
			// The same visit at the time of this entry.
			blob = append(append(fieldBytes(1, timestampBytes(start, 0)), fieldBytes(2, timestampBytes(end, 0))...), skipTimes(blob)...)
		}
		rows = append(rows, testRow(1, "SyntheticPhone", fmt.Sprintf("entry-%06d", i), start, end, kind, blob))
	}
	return rows
}

// skipTimes drops the two times at the start of a test blob.
func skipTimes(blob []byte) []byte {
	for range 2 {
		length, next, _ := readVarint(blob, 1)
		blob = blob[next+int(length):]
	}
	return blob
}

func speedState(t *testing.T, rows []segmentRow) string {
	t.Helper()
	stateDir := t.TempDir()
	var objects []archiveSnapshot
	for first := 0; first < len(rows); first += 1024 {
		block := rows[first:min(first+1024, len(rows))]
		objects = append(objects, archiveSnapshot{ElementID: fmt.Sprintf("1;semantic_segment_table;%d;%d", first, first+1023), DatabaseID: 1, Data: snapshotBytes(1, "SyntheticPhone", block)})
	}
	if err := writeArchive(stateDir, objects, speedStart); err != nil {
		t.Fatal(err)
	}
	cache := map[string]map[string]any{}
	for number := range speedPlaces {
		cache[feature(uint64(number))] = map[string]any{"name": fmt.Sprintf("Place %d", number), "address": fmt.Sprintf("1 Sample Road, 90210 Town %d, Exampleland", number%40)}
	}
	data, err := json.Marshal(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "place_cache_api.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return stateDir
}

func timed(t *testing.T, name string, work func()) {
	t.Helper()
	began := time.Now()
	work()
	took := time.Since(began)
	t.Logf("%s: %s", name, took.Round(10*time.Millisecond))
	if took > speedLimit {
		t.Errorf("%s took %s, more than %s", name, took, speedLimit)
	}
}

func TestSpeedOfFullExport(t *testing.T) {
	stateDir := speedState(t, speedRows())
	timed(t, "export -format full", func() {
		if status := run([]string{"export", "-state-dir", stateDir, "-format", "full", "-o", filepath.Join(stateDir, "full.json")}, io.Discard, os.Stderr); status != 0 {
			t.Fatal("export failed")
		}
	})
}

func TestSpeedOfReportWithTrips(t *testing.T) {
	stateDir := speedState(t, speedRows())
	timed(t, "report -trips", func() {
		if status := run([]string{"report", "-state-dir", stateDir, "-trips"}, io.Discard, os.Stderr); status != 0 {
			t.Fatal("report failed")
		}
	})
}

func TestSpeedOfNewDataWithMainDevice(t *testing.T) {
	rows := speedRows()
	// Every second entry is of the main phone, so the other one is cut around it.
	for i := range rows {
		if i%2 == 1 || i == len(rows)-2 {
			rows[i].DatabaseID, rows[i].Model = 2, "MainPhone"
		}
	}
	now := speedStart.Add(speedSegments*10*time.Minute + 30*24*time.Hour)
	timed(t, "new data with a main device", func() {
		result, err := prepareSegments(rows, rows, stateFile{}, time.Time{}, now, 48*time.Hour, []string{"MainPhone"})
		if err != nil || len(result.Output) == 0 {
			t.Fatal("no output", err)
		}
	})
}
