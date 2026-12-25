package main

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// syncSetup serves one download with the given rows of a synthetic phone.
func syncSetup(t *testing.T, rows ...segmentRow) (args []string, root string, frame []byte) {
	t.Helper()
	setTestClock(t, time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	key := newTestKey(30)
	element := testElement(1, 0, "SyntheticPhone", rows, key, true)
	runHealthyServers(t, element)
	root = t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic-email", "synthetic-android", "synthetic-master"))
	args = []string{"sync", "-credentials", credentialsPath, "-state-dir", filepath.Join(root, "state"), "-out-dir", filepath.Join(root, "out")}
	return args, root, grpcFrame(t, batchResponse(nil, element), false)
}

func oldPath(id string, hours int) segmentRow {
	end := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC).Add(-time.Duration(hours) * time.Hour).Unix()
	return testRow(1, "SyntheticPhone", id, end-60, end, 3, pathBlob(end-60, end, intPtr(0), []uint64{0}, false))
}

func TestRawKeepsTheAnswersAsReceived(t *testing.T) {
	args, root, frame := syncSetup(t, oldPath("old", 130), oldPath("new", 24))
	commandOutput(t, append(args, "-raw", filepath.Join(root, "raw"))...)
	files := outputFiles(t, filepath.Join(root, "raw"))
	if len(files) != 1 || !strings.HasSuffix(files[0], "-page-1.grpc") {
		t.Fatal("wrong raw files", files)
	}
	data, err := os.ReadFile(filepath.Join(root, "raw", files[0]))
	if err != nil || !bytes.Equal(data, frame) {
		t.Fatal("the raw file is not the answer", err)
	}
}

func TestSettleAboveFourteenDaysIsRefused(t *testing.T) {
	args, _, _ := syncSetup(t, oldPath("old", 130))
	var output bytes.Buffer
	if status := run(append(args, "-settle", "337h"), &output, &output); status != 1 || !strings.Contains(output.String(), "14 days") {
		t.Fatal(status, output.String())
	}
}

func TestFileOfAFailedProgramIsRemovedAtTheNextRun(t *testing.T) {
	args, root, _ := syncSetup(t, oldPath("old", 130), oldPath("new", 24))
	program := filepath.Join(root, "program")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	args = append(args, "-exec", program)
	var discard bytes.Buffer
	out := filepath.Join(root, "out")
	if status := run(args, &discard, &discard); status != 1 || len(outputFiles(t, out)) != 1 {
		t.Fatal("the failed run must leave its file")
	}
	first := outputFiles(t, out)[0]
	setTestClock(t, time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC))
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	commandOutput(t, args...)
	if files := outputFiles(t, out); len(files) != 1 || files[0] == first {
		t.Fatal("the old file is still there, or the new one is not", files)
	}
}

func TestOutputDetailsAsInPython(t *testing.T) {
	// Hours with a thousands separator.
	stateDir := archiveState(t, testRow(1, "SyntheticPhone", "long", 0, 2000*3600, 2, activityBlob(0, 2000*3600, intPtr(0))))
	if text := commandOutput(t, "report", "-state-dir", stateDir); !bytes.Contains(text, []byte(" 2,000 h in motion")) {
		t.Fatalf("report: %s", text)
	}
	// A place without a town has the town null.
	full := buildFull([]map[string]any{
		{"startTime": "2025-01-01T00:00:00+00:00", "endTime": "2025-01-02T00:00:00+00:00", "trip": map[string]any{"name": "t"}},
		{"startTime": "2025-01-01T01:00:00+00:00", "endTime": "2025-01-01T02:00:00+00:00",
			"visit": map[string]any{"topCandidate": map[string]any{"featureId": "a"}}},
	}, map[string]map[string]any{"a": {"name": "Sample"}})
	trip := full["trips"].([]map[string]any)[0]
	if town, ok := trip["topPlaces"].([]map[string]any)[0]["town"]; !ok || town != nil {
		t.Fatal("town is not null", town)
	}
	// Three letters in more than three bytes are a state, not a town.
	got := parseLocation("Old Square, Sampletown, \u00c5\u00d8\u00c6 12345, Northland")
	if got["adminArea"] != "\u00c5\u00d8\u00c6" || got["town"] != "Sampletown" {
		t.Fatal(got)
	}
}

func TestNumbersThatJSONDoesNotHaveAreLeftOut(t *testing.T) {
	for _, value := range []float32{float32(math.NaN()), float32(math.Inf(1))} {
		top := append(fieldVarint(1, 2), fieldFixed32(2, math.Float32bits(value))...)
		activity := append(fieldBytes(6, top), fieldFixed32(3, math.Float32bits(value))...)
		blob := append(fieldBytes(1, timestampBytes(1000, 0)), fieldBytes(2, timestampBytes(2000, 0))...)
		blob = append(blob, fieldBytes(3, fieldBytes(2, activity))...)
		stateDir := archiveState(t, testRow(1, "SyntheticPhone", "a", 1000, 2000, 2, blob))
		text := commandOutput(t, "export", "-state-dir", stateDir)
		if bytes.Contains(text, []byte("probability")) || bytes.Contains(text, []byte("distanceMeters")) {
			t.Fatalf("export: %s", text)
		}
	}
}
