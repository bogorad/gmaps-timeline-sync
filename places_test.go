package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// placeVisit is a visit of the invented place with the given number.
func placeVisit(number uint64, visit int) segmentRow {
	start := int64(1_700_000_000 + visit*3600)
	feature := append(fieldFixed64(1, number), fieldFixed64(2, number)...)
	top := append(fieldBytes(1, feature), fieldBytes(5, pointBytes(testLat, testLon))...)
	candidate := append(fieldFixed32(2, math.Float32bits(0.5)), fieldBytes(4, top)...)
	blob := append(fieldBytes(1, timestampBytes(start, 0)), fieldBytes(2, timestampBytes(start+60, 0))...)
	blob = append(blob, fieldBytes(3, fieldBytes(1, candidate))...)
	return testRow(1, "SyntheticPhone", fmt.Sprintf("visit-%d", visit), start, start+60, 1, blob)
}

func feature(number uint64) string { return fmt.Sprintf("0x%016x:0x%016x", number, number) }

func archiveState(t *testing.T, rows ...segmentRow) string {
	t.Helper()
	stateDir := t.TempDir()
	object := testObject("1;semantic_segment_table;1;1024", 1, snapshotBytes(1, "SyntheticPhone", rows))
	if err := writeArchive(stateDir, []archiveObject{object}, time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	return stateDir
}

// placesServer answers each request with the next of the given answers and
// records the place ids.
type placeAnswer struct {
	status int
	body   string
}

func placesServer(t *testing.T, answers ...placeAnswer) *[]string {
	t.Helper()
	asked := &[]string{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Goog-Api-Key") != "synthetic-api-key" || request.URL.RawQuery != "" {
			t.Error("the key is not only in its header")
		}
		if request.Header.Get("X-Goog-FieldMask") != placesFields {
			t.Error("wrong field mask")
		}
		answer := placeAnswer{200, `{"displayName":{"text":"Sample"}}`}
		if len(*asked) < len(answers) {
			answer = answers[len(*asked)]
		}
		*asked = append(*asked, strings.TrimPrefix(request.URL.Path, "/"))
		writer.WriteHeader(answer.status)
		_, _ = io.WriteString(writer, answer.body)
	}))
	t.Cleanup(server.Close)
	old := placesEndpoint
	placesEndpoint = server.URL + "/"
	t.Cleanup(func() { placesEndpoint = old })
	return asked
}

func keyFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("synthetic-api-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func places(t *testing.T, stateDir string, extra ...string) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	args := append([]string{"places", "-state-dir", stateDir}, extra...)
	status := run(args, &stdout, &stderr)
	logs := stdout.String() + stderr.String()
	if strings.Contains(logs, "synthetic-api-key") || strings.Contains(logs, "ChIJ") || strings.Contains(logs, "0x000") {
		t.Fatalf("the log holds a key or a place: %s", logs)
	}
	return status, logs
}

func apiPlaces(t *testing.T, stateDir string, extra ...string) (int, string) {
	t.Helper()
	return places(t, stateDir, append([]string{"-api-key-file", keyFile(t)}, extra...)...)
}

func cacheOf(t *testing.T, stateDir string) map[string]map[string]any {
	t.Helper()
	cache, err := readPlaceCache(filepath.Join(stateDir, placeCacheFile))
	if err != nil {
		t.Fatal(err)
	}
	return cache
}

func TestPlacesAsksEachPlaceOnceAndKeepsTheWholeAnswer(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(1, 1), placeVisit(2, 2), placeVisit(3, 3), placeVisit(4, 4))
	asked := placesServer(t,
		placeAnswer{200, `{"displayName":{"text":"One"},"formattedAddress":"1 Sample Road","unknownField":{"a":1}}`},
		placeAnswer{404, `{"error":{"status":"NOT_FOUND"}}`},
		placeAnswer{400, `{"error":{"status":"INVALID_ARGUMENT","message":"Not a valid Place ID"}}`},
		placeAnswer{200, `{}`},
	)
	if status, logs := apiPlaces(t, stateDir); status != 0 || !strings.Contains(logs, "4 distinct places; 0 cached; 4 to resolve") {
		t.Fatal(status, logs)
	}
	cache := cacheOf(t, stateDir)
	if len(cache) != 4 || cache[feature(1)]["name"] != "One" || cache[feature(1)]["response"].(map[string]any)["unknownField"] == nil {
		t.Fatalf("cache is wrong: %v", cache)
	}
	if status, logs := apiPlaces(t, stateDir); status != 0 || !strings.Contains(logs, "4 cached; 0 to resolve") || len(*asked) != 4 {
		t.Fatal("a final answer was asked again", status, logs, len(*asked))
	}
}

func TestPlacesTemporaryFailuresAreNotSaved(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1), placeVisit(3, 2))
	asked := placesServer(t, placeAnswer{200, `{"displayName":{"text":"One"}}`}, placeAnswer{503, "down"}, placeAnswer{200, "not JSON"})
	if status, logs := apiPlaces(t, stateDir); status != 1 || !strings.Contains(logs, "a later run tries them again") {
		t.Fatal(status, logs)
	}
	if len(cacheOf(t, stateDir)) != 1 {
		t.Fatal("a temporary failure was saved")
	}
	if status, _ := apiPlaces(t, stateDir); status != 0 || len(*asked) != 5 || len(cacheOf(t, stateDir)) != 3 {
		t.Fatal("the failed places were not tried again")
	}
}

func TestPlacesStopsAndKeepsEarlierAnswers(t *testing.T) {
	for name, test := range map[string]struct {
		answer  placeAnswer
		message string
	}{
		"throttling": {placeAnswer{429, "slow"}, "throttling or quota"},
		"quota":      {placeAnswer{403, "Quota exceeded"}, "throttling or quota"},
		"wrong key":  {placeAnswer{400, `{"error":{"status":"INVALID_ARGUMENT","message":"API key not valid"}}`}, "API key is refused"},
		"forbidden":  {placeAnswer{403, "PERMISSION_DENIED"}, "API key is refused"},
		"other 418":  {placeAnswer{418, "teapot"}, "unexpected HTTP status 418"},
	} {
		t.Run(name, func(t *testing.T) {
			stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1), placeVisit(3, 2))
			asked := placesServer(t, placeAnswer{200, `{}`}, test.answer)
			if status, logs := apiPlaces(t, stateDir); status != 1 || !strings.Contains(logs, test.message) {
				t.Fatal(status, logs)
			}
			if len(cacheOf(t, stateDir)) != 1 || len(*asked) != 2 {
				t.Fatal("wrong cache or number of requests after a stop")
			}
		})
	}
}

func TestPlacesUnclear400WaitsForTheNextMonth(t *testing.T) {
	rows := []segmentRow{}
	answers := []placeAnswer{}
	for number := 1; number <= 7; number++ {
		rows = append(rows, placeVisit(uint64(number), number))
	}
	for range 6 {
		answers = append(answers, placeAnswer{400, `{"error":{"status":"INVALID_ARGUMENT","message":"something"}}`})
	}
	stateDir := archiveState(t, rows...)
	asked := placesServer(t, answers...)
	setTestClock(t, time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	// Six unclear answers neither stop the run nor make it fail.
	status, logs := apiPlaces(t, stateDir)
	if status != 0 || len(*asked) != 7 || !strings.Contains(logs, "6 places had an unclear answer") {
		t.Fatal(status, logs, len(*asked))
	}
	if cache := cacheOf(t, stateDir); len(cache) != 1 || cache[feature(7)] == nil {
		t.Fatal("an unclear answer is not a final one", cache)
	}
	setTestClock(t, time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	if status, _ := apiPlaces(t, stateDir); status != 0 || len(*asked) != 7 {
		t.Fatal("asked again in the same month")
	}
	setTestClock(t, time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	if status, _ := apiPlaces(t, stateDir); status != 0 || len(*asked) != 13 || len(cacheOf(t, stateDir)) != 7 {
		t.Fatal("not tried again in the next month")
	}
}

// A wrong request gives a 400 for each place. It must not use up the month or note the places.
func TestPlacesStopsWhenEachAnswerIsUnclear(t *testing.T) {
	rows := []segmentRow{}
	answers := []placeAnswer{}
	for number := 1; number <= maxUnclearStart+5; number++ {
		rows = append(rows, placeVisit(uint64(number), number))
	}
	for range maxUnclearStart {
		answers = append(answers, placeAnswer{400, `{"error":{"status":"INVALID_ARGUMENT","message":"something"}}`})
	}
	stateDir := archiveState(t, rows...)
	asked := placesServer(t, answers...)
	if status, logs := apiPlaces(t, stateDir); status != 1 || len(*asked) != maxUnclearStart || !strings.Contains(logs, "all unclear") {
		t.Fatal(status, logs, len(*asked))
	}
	if status, _ := apiPlaces(t, stateDir); status != 0 || len(cacheOf(t, stateDir)) != maxUnclearStart+5 {
		t.Fatal("the places were noted as unclear")
	}
}

func TestPlacesStopsAfterFailuresInARow(t *testing.T) {
	rows := []segmentRow{}
	for number := 1; number <= 8; number++ {
		rows = append(rows, placeVisit(uint64(number), number))
	}
	answers := []placeAnswer{}
	for range 8 {
		answers = append(answers, placeAnswer{500, "down"})
	}
	asked := placesServer(t, answers...)
	if status, logs := apiPlaces(t, archiveState(t, rows...)); status != 1 || !strings.Contains(logs, "failures in a row") || len(*asked) != maxPlaceFailures {
		t.Fatal(status, logs, len(*asked))
	}
}

func TestPlacesMonthlyLimit(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1), placeVisit(3, 2), placeVisit(4, 3))
	asked := placesServer(t)
	// 07:30 UTC on the first day of January is still December in Pacific time.
	setTestClock(t, time.Date(2027, 1, 1, 7, 30, 0, 0, time.UTC))
	status, logs := apiPlaces(t, stateDir, "-monthly-limit", "2")
	if status != 0 || len(*asked) != 2 || !strings.Contains(logs, "monthly limit of 2 requests is reached; 2 places remain") {
		t.Fatal(status, logs, len(*asked))
	}
	var count requestCount
	data, _ := os.ReadFile(filepath.Join(stateDir, placesCountFile))
	if json.Unmarshal(data, &count) != nil || count != (requestCount{Month: "2026-12", Requests: 2}) {
		t.Fatalf("wrong count: %s", data)
	}
	setTestClock(t, time.Date(2027, 1, 1, 8, 30, 0, 0, time.UTC))
	if status, _ := apiPlaces(t, stateDir, "-monthly-limit", "2"); status != 0 || len(*asked) != 4 {
		t.Fatal("a new Pacific month did not start a new count")
	}
}

func TestCommandErrors(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0))
	empty := t.TempDir()
	for _, args := range [][]string{
		{}, {"unknown"}, {"export"}, {"export", "-state-dir", empty}, {"export", "-state-dir", stateDir, "extra"},
		{"places", "-state-dir", stateDir}, {"sync", "-state-dir", empty},
	} {
		if status := run(args, io.Discard, io.Discard); status != 1 {
			t.Errorf("%v: status %d", args, status)
		}
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Error("a read command wrote files")
	}
	for _, args := range [][]string{{"help"}, {"sync", "-h"}} {
		if status := run(args, io.Discard, io.Discard); status != 0 {
			t.Errorf("%v: status %d", args, status)
		}
	}
}
