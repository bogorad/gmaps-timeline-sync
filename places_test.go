package main

import (
	"bytes"
	"database/sql"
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
	args := append([]string{"places", "-state-dir", stateDir, "-delay", "1ns"}, extra...)
	status := run(args, &stdout, &stderr)
	logs := stdout.String() + stderr.String()
	if strings.Contains(logs, "synthetic-api-key") || strings.Contains(logs, "ChIJ") || strings.Contains(logs, "0x000") {
		t.Fatalf("the log holds a key or a place: %s", logs)
	}
	return status, logs
}

func apiPlaces(t *testing.T, stateDir string, extra ...string) (int, string) {
	t.Helper()
	return places(t, stateDir, append([]string{"-method", "api", "-api-key-file", keyFile(t)}, extra...)...)
}

func cacheOf(t *testing.T, stateDir string) map[string]map[string]any {
	t.Helper()
	cache, err := readPlaceCache(filepath.Join(stateDir, "place_cache_api.json"))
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
		"CAPTCHA":    {placeAnswer{403, "please solve this CAPTCHA"}, "CAPTCHA"},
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

func TestPlacesUnclear400IsTemporary(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1))
	asked := placesServer(t, placeAnswer{400, `{"error":{"status":"INVALID_ARGUMENT","message":"something"}}`}, placeAnswer{200, `{}`})
	if status, logs := apiPlaces(t, stateDir); status != 1 || !strings.Contains(logs, "temporary failure: HTTP 400") {
		t.Fatal(status, logs)
	}
	if cache := cacheOf(t, stateDir); len(*asked) != 2 || len(cache) != 1 || cache[feature(2)] == nil {
		t.Fatal("the search did not go on with the next place", cache)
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

func TestPlacesLimitAndMonthlyLimit(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1), placeVisit(3, 2), placeVisit(4, 3))
	asked := placesServer(t)
	// 07:30 UTC on the first day of January is still December in Pacific time.
	setTestClock(t, time.Date(2027, 1, 1, 7, 30, 0, 0, time.UTC))
	if status, _ := apiPlaces(t, stateDir, "-limit", "1", "-monthly-limit", "2"); status != 0 || len(*asked) != 1 {
		t.Fatal("-limit was not obeyed")
	}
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

func TestPlacesImportsAnExistingCache(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1), placeVisit(3, 2))
	// The form of timeline-export: a name, a final error, a temporary error.
	source := filepath.Join(t.TempDir(), "cache.json")
	data := fmt.Sprintf(`{%q:{"name":"One"},%q:{"error":"HTTP 404","detail":"NOT_FOUND"},%q:{"error":"HTTP 429"}}`, feature(1), feature(2), feature(3))
	if err := os.WriteFile(source, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	asked := placesServer(t)
	if status, logs := apiPlaces(t, stateDir, "-import-cache", source); status != 0 || len(*asked) != 1 {
		t.Fatal(status, logs, len(*asked))
	}
	if cache := cacheOf(t, stateDir); cache[feature(1)]["name"] != "One" || cache[feature(3)]["name"] != "Sample" {
		t.Fatal("import lost or kept the wrong records")
	}
	if status, _ := apiPlaces(t, stateDir, "-import-cache", source+".missing"); status != 1 {
		t.Fatal("a missing import file was accepted")
	}
}

func TestPlacesBothMethodsShareTheCache(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 1), placeVisit(3, 2))
	// A stand-in for gmaps-timeline-places that records what it gets.
	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "record")
	script := "#!/bin/sh\n{ echo \"$@\"; cat; } >" + record + "\n"
	if err := os.WriteFile(filepath.Join(bin, browserProgramName), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	browserCache := fmt.Sprintf(`{%q:{"name":"One","ftidMatch":true}}`, feature(1))
	if err := os.WriteFile(filepath.Join(stateDir, "place_cache_browser.json"), []byte(browserCache), 0600); err != nil {
		t.Fatal(err)
	}
	asked := placesServer(t)
	if status, _ := apiPlaces(t, stateDir, "-limit", "1"); status != 0 || len(*asked) != 1 {
		t.Fatal("api asked a place that the browser answered")
	}
	if status, logs := places(t, stateDir, "-method", "browser", "-browser", "/bin/sample-chromium"); status != 0 {
		t.Fatal(status, logs)
	}
	got, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(lines) != 2 || lines[1] != feature(3) {
		t.Fatalf("the browser got the wrong places: %q", lines)
	}
	if !strings.Contains(lines[0], "--start-browser /bin/sample-chromium") || !strings.Contains(lines[0], "place_cache_browser.json") {
		t.Fatal("wrong arguments: " + lines[0])
	}
}

func TestSQLiteExportKeepsEveryRowOfEveryDevice(t *testing.T) {
	// Two devices with the same row numbers 1 to 40 and different entries at the same
	// times, so that a new number for one row meets the number of a later one.
	stateDir := t.TempDir()
	var objects []archiveObject
	for database := uint64(1); database <= 2; database++ {
		data := fieldString(1, "semantic_segment_table")
		for _, name := range []string{"_id", "segment_id", "segment_type", "semantic_segment", "start_timestamp_seconds"} {
			data = append(data, fieldString(4, name)...)
		}
		for number := range 40 {
			id := number + 1
			blob := pathBlob(int64(1000+number), int64(2000+number), intPtr(0), []uint64{0}, number == 0)
			row := []byte{}
			for _, value := range [][]byte{fieldVarint(1, uint64(id)), fieldString(3, fmt.Sprintf("%d-%d", database, number)),
				fieldVarint(1, 3), fieldBytes(4, blob), fieldVarint(1, uint64(1000+number))} {
				row = append(row, fieldBytes(1, value)...)
			}
			data = append(data, fieldBytes(5, row)...)
		}
		data = append(data, fieldVarint(6, database)...)
		objects = append(objects, testObject(fmt.Sprint(database), database, data))
	}
	if err := writeArchive(stateDir, objects, time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	var document struct {
		SemanticSegments []any `json:"semanticSegments"`
	}
	if err := json.Unmarshal(commandOutput(t, "export", "-state-dir", stateDir, "-include-deleted"), &document); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "odlh-storage.db")
	commandOutput(t, "export", "-state-dir", stateDir, "-format", "sqlite", "-include-deleted", "-o", out)
	db, err := sql.Open("sqlite", out)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows, numbers, sources int
	err = db.QueryRow("SELECT count(*), count(DISTINCT _id), count(DISTINCT database_id || ':' || source_id) FROM semantic_segment_table").Scan(&rows, &numbers, &sources)
	if err != nil || len(document.SemanticSegments) != 80 || rows != 80 || numbers != 80 || sources != 80 {
		t.Fatal("rows are lost", err, len(document.SemanticSegments), rows, numbers, sources)
	}
}

func TestSQLiteExportKeepsAllColumns(t *testing.T) {
	// Two devices with the same row number and a column that is not known.
	object := func(database uint64, segment string) archiveObject {
		data := fieldString(1, "semantic_segment_table")
		for _, name := range []string{"_id", "segment_id", "semantic_segment", "fprint", "new_column"} {
			data = append(data, fieldString(4, name)...)
		}
		row := []byte{}
		for _, value := range [][]byte{fieldVarint(1, 7), fieldString(3, segment), fieldBytes(4, fieldVarint(9, 1)),
			fieldVarint(1, uint64(math.MaxUint64)), fieldString(3, "kept")} {
			row = append(row, fieldBytes(1, value)...)
		}
		data = append(data, fieldBytes(5, row)...)
		data = append(data, fieldVarint(6, database)...)
		return testObject(fmt.Sprint(database), database, data)
	}
	stateDir := t.TempDir()
	if err := writeArchive(stateDir, []archiveObject{object(1, "a"), object(2, "b")}, time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "odlh-storage.db")
	commandOutput(t, "export", "-state-dir", stateDir, "-format", "sqlite", "-o", out)
	db, err := sql.Open("sqlite", out)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var rows, devices, source int
	var fprint int64
	var added string
	err = db.QueryRow("SELECT count(*), count(DISTINCT database_id), min(fprint), min(new_column), min(source_id) FROM semantic_segment_table").Scan(&rows, &devices, &fprint, &added, &source)
	if err != nil || rows != 2 || devices != 2 || fprint != -1 || added != "kept" || source != 7 {
		t.Fatal("wrong table", err, rows, devices, fprint, added, source)
	}
	info, err := os.Stat(out)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("wrong mode")
	}
}

func TestStatusAndCommandErrors(t *testing.T) {
	stateDir := archiveState(t, placeVisit(1, 0), placeVisit(2, 30))
	if got := string(commandOutput(t, "status", "-state-dir", stateDir)); got != "database=1 model=SyntheticPhone entries=2 first=2023-11-14 newest=2023-11-16\n" {
		t.Fatalf("status: %q", got)
	}
	empty := t.TempDir()
	for _, args := range [][]string{
		{}, {"unknown"}, {"status"}, {"status", "-state-dir", empty}, {"export", "-state-dir", stateDir, "-format", "xml"},
		{"export", "-state-dir", stateDir, "-format", "sqlite"}, {"places", "-state-dir", stateDir},
		{"sync", "-state-dir", empty}, {"report", "-state-dir", stateDir, "extra"},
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
