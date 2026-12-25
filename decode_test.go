package main

import (
	"math"
	"strings"
	"testing"
)

func TestDecodePathNegativeOffsetLargeOffsetsAndAbsoluteTime(t *testing.T) {
	start := int64(1700000000)
	end := start + 60
	row := testRow(1, "MainPhone-1", "path", start, end, 3, pathBlob(start, end, intPtr(-300), []uint64{1, 130}, false))
	segments, decodeErrors, err := decodeRows([]segmentRow{row})
	if err != nil || decodeErrors != 0 || len(segments) != 1 {
		t.Fatal("path segment did not decode")
	}
	output := segments[0].Output
	if output["startTimeTimezoneUtcOffsetMinutes"] != -300 || output["endTimeTimezoneUtcOffsetMinutes"] != -300 {
		t.Fatal("negative UTC offset was not decoded")
	}
	if output["startTime"] != "2023-11-14T17:13:20-05:00" {
		t.Fatal("negative UTC offset did not keep the correct absolute start time")
	}
	if output["endTime"] != "2023-11-14T17:14:20-05:00" {
		t.Fatal("negative UTC offset did not keep the correct absolute end time")
	}
	path, ok := output["timelinePath"].([]map[string]any)
	if !ok || len(path) != 2 {
		t.Fatal("timelinePath has the wrong point count")
	}
	if path[0]["point"] != testCoordinate || path[0]["durationMinutesOffsetFromStartTime"] != "1" {
		t.Fatal("first path point is wrong")
	}
	if path[1]["durationMinutesOffsetFromStartTime"] != "130" {
		t.Fatal("packed offset above 127 was not decoded")
	}
	if path[1]["time"] != "2023-11-15T00:23:20Z" {
		t.Fatal("path point absolute time is wrong")
	}
}

func TestDecodePathOffsetComesFromSameDevice(t *testing.T) {
	base := int64(1800000000)
	rows := []segmentRow{
		testRow(1, "MainPhone-1", "db1-anchor", base, base+60, 1, visitBlob(base, base+60, intPtr(-300), false)),
		testRow(1, "MainPhone-1", "db1-path", base+120, base+180, 3, pathBlob(base+120, base+180, nil, []uint64{0}, false)),
		testRow(2, "MainPhone-1", "db2-path-leading", base+240, base+300, 3, pathBlob(base+240, base+300, nil, []uint64{0}, false)),
		testRow(2, "MainPhone-1", "db2-anchor", base+360, base+420, 1, visitBlob(base+360, base+420, intPtr(120), false)),
		testRow(2, "MainPhone-1", "db2-path-trailing", base+480, base+540, 3, pathBlob(base+480, base+540, nil, []uint64{0}, false)),
	}
	segments, _, err := decodeRows(rows)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	byID := map[string]decodedSegment{}
	for _, segment := range segments {
		byID[segment.ID] = segment
	}
	if byID["db1-path"].Output["startTimeTimezoneUtcOffsetMinutes"] != -300 {
		t.Fatal("earlier device offset was not used")
	}
	if byID["db2-path-leading"].Output["startTimeTimezoneUtcOffsetMinutes"] != 120 {
		t.Fatal("nearest later device offset was not used")
	}
	if byID["db2-path-trailing"].Output["startTimeTimezoneUtcOffsetMinutes"] != 120 {
		t.Fatal("same-device offset was mixed with another database")
	}
}

func TestDecodeVisitAndActivityNames(t *testing.T) {
	start := int64(1900000000)
	visitRow := testRow(1, "MainPhone-1", "visit", start, start+60, 1, visitBlob(start, start+60, intPtr(-300), true))
	activityRow := testRow(1, "MainPhone-1", "activity", start+120, start+180, 2, activityBlob(start+120, start+180, intPtr(-300)))
	segments, _, err := decodeRows([]segmentRow{visitRow, activityRow})
	if err != nil || len(segments) != 2 {
		t.Fatal("visit and activity did not decode")
	}
	byID := map[string]map[string]any{}
	for _, segment := range segments {
		byID[segment.ID] = segment.Output
	}
	visit, ok := byID["visit"]["visit"].(map[string]any)
	if !ok || visit["isConfirmed"] != true {
		t.Fatal("visit fields are incomplete")
	}
	if probability, ok := visit["probability"].(float64); !ok || math.Abs(probability-0.8) > 1e-6 {
		t.Fatal("visit probability is wrong")
	}
	top, ok := visit["topCandidate"].(map[string]any)
	if !ok {
		t.Fatal("visit top candidate is missing")
	}
	if top["placeId"] != testPlaceID {
		t.Fatal("placeId is wrong")
	}
	if top["placeUrl"] != "https://www.google.com/maps/place/?q=place_id:"+testPlaceID {
		t.Fatal("placeUrl is wrong")
	}
	if top["featureId"] != "0x0102030405060708:0x1112131415161718" {
		t.Fatal("featureId is wrong")
	}
	location, ok := top["placeLocation"].(map[string]any)
	if !ok || location["latLng"] != testCoordinate {
		t.Fatal("visit coordinate was not decoded")
	}
	if top["semanticType"] != "HOME" || top["semanticTypeCode"] != uint64(1) || top["placeTypeCode"] != uint64(42) {
		t.Fatal("visit place fields are wrong")
	}
	activity, ok := byID["activity"]["activity"].(map[string]any)
	if !ok {
		t.Fatal("activity is missing")
	}
	if distance, ok := activity["distanceMeters"].(float64); !ok || math.Abs(distance-123.46) > 1e-6 {
		t.Fatal("activity distance is wrong")
	}
	activityTop, ok := activity["topCandidate"].(map[string]any)
	if !ok || activityTop["type"] != "walking" || activityTop["typeCode"] != uint64(2) {
		t.Fatal("activity top candidate is wrong")
	}
}

func TestDecodeSkipsTripsAndDeletedSegments(t *testing.T) {
	start := int64(1950000000)
	deleted := testRow(1, "MainPhone-1", "deleted", start, start+60, 3, pathBlob(start, start+60, intPtr(0), []uint64{0}, true))
	trip := testRow(1, "MainPhone-1", "trip", start+60, start+120, 4, pathBlob(start+60, start+120, intPtr(0), []uint64{0}, false))
	segments, decodeErrors, err := decodeRows([]segmentRow{deleted, trip})
	if err != nil || decodeErrors != 0 || len(segments) != 0 {
		t.Fatal("deleted segment or trip was written")
	}
}

func TestDecodeErrorThresholdIsOnePercent(t *testing.T) {
	start := int64(1960000000)
	validBlob := visitBlob(start, start+60, intPtr(0), false)
	rows := make([]segmentRow, 0, 100)
	for index := 0; index < 99; index++ {
		rows = append(rows, testRow(1, "MainPhone-1", "ok", start, start+60, 1, validBlob))
	}
	rows = append(rows, testRow(1, "MainPhone-1", "bad", start, start+60, 1, []byte{0xff}))
	segments, decodeErrors, err := decodeRows(rows)
	if err != nil || decodeErrors != 1 || len(segments) != 99 {
		t.Fatal("one failed decode in one hundred was not allowed")
	}
	rows[99] = testRow(1, "MainPhone-1", "bad", start, start+60, 1, []byte{0xff})
	rows[98] = testRow(1, "MainPhone-1", "bad2", start, start+60, 1, []byte{0xff})
	if _, _, err := decodeRows(rows); err == nil || !strings.Contains(err.Error(), "more than 1 percent") {
		t.Fatal("more than one percent decode errors was accepted")
	}
}

func TestActivityNamesAndShortWords(t *testing.T) {
	for code, want := range map[uint64][2]string{
		0: {"unknown", "unknown"}, 1: {"code_1", "code_1"}, 2: {"walking", "on foot"}, 3: {"cycling", "bicycle"},
		4: {"in vehicle", "road"}, 5: {"flying", "air"}, 6: {"running", "running"}, 7: {"in bus", "bus"},
		8: {"in train", "train"}, 9: {"in subway", "underground"}, 10: {"in tram", "tram"}, 11: {"in ferry", "ferry"},
		29: {"in passenger vehicle", "car"}, 30: {"motorcycling", "motorcycle"}, 31: {"sailing", "boat"},
		36: {"in vehicle", "road"}, 42: {"code_42", "code_42"},
	} {
		if name := activityType(code); name != want[0] || modeShort(name) != want[1] {
			t.Errorf("code %d: %q, %q", code, name, modeShort(name))
		}
	}
}
