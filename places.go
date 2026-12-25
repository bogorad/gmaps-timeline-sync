package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the monthly count uses the Pacific time of Google
)

// Each method has one cache, in the format of timeline-export: an object with
// one record for each feature id. Both methods read both caches, so no place
// is asked a second time.
var placeCacheFiles = []string{"place_cache_browser.json", "place_cache_api.json"}

const (
	placesFields       = "displayName,formattedAddress,addressComponents,primaryTypeDisplayName,types,businessStatus"
	placesCountFile    = "places_api_requests.json"
	maxPlaceFailures   = 5
	defaultMonthlyMax  = 4900
	defaultAPIDelay    = 50 * time.Millisecond
	browserProgramName = "gmaps-timeline-places"
)

var placesEndpoint = testEndpoint("GMAPS_TIMELINE_PLACES_URL", "https://places.googleapis.com/v1/places/")

// answered tells whether a cache record is a final answer: a name, or the
// certain knowledge that there is none. A temporary failure is not.
func answered(record map[string]any) bool {
	if record == nil {
		return false
	}
	failure := stringValue(record["error"])
	if stringValue(record["name"]) != "" || failure == "" || record["final"] == true {
		return true
	}
	// Records of timeline-export have no "final" field.
	return failure == "HTTP 404" || (failure == "HTTP 400" && namesPlaceID(stringValue(record["detail"])))
}

func namesPlaceID(text string) bool {
	text = strings.ToLower(text)
	return strings.Contains(text, "place id") || strings.Contains(text, "place_id") || strings.Contains(text, "placeid")
}

func readPlaceCache(path string) (map[string]map[string]any, error) {
	cache := map[string]map[string]any{}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cache, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read cache %s", filepath.Base(path))
	}
	if err := json.Unmarshal(data, &cache); err != nil || cache == nil {
		return nil, fmt.Errorf("cache %s is not valid JSON", filepath.Base(path))
	}
	return cache, nil
}

func writePlaceCache(path string, cache map[string]map[string]any) error {
	data, err := json.MarshalIndent(cache, "", " ")
	if err != nil {
		return fmt.Errorf("cannot encode cache")
	}
	return writeAtomic(path, append(data, '\n'), 0600)
}

// loadPlaceCache joins both caches. An answer wins over a failure, and a name
// wins over no name.
func loadPlaceCache(stateDir string) (map[string]map[string]any, error) {
	joined := map[string]map[string]any{}
	for _, name := range placeCacheFiles {
		cache, err := readPlaceCache(filepath.Join(stateDir, name))
		if err != nil {
			return nil, err
		}
		for feature, record := range cache {
			old := joined[feature]
			if stringValue(old["name"]) != "" && stringValue(record["name"]) == "" {
				continue
			}
			if answered(old) && !answered(record) {
				continue
			}
			joined[feature] = record
		}
	}
	return joined, nil
}

type place struct{ feature, id string }

// visitedPlaces gives each place of the visits once, in the order of the
// visits.
func visitedPlaces(rows []segmentRow) []place {
	segments, _ := decodeAll(rows)
	seen := map[string]bool{}
	places := []place{}
	for _, segment := range selectSegments(segments, false, false) {
		top := valueMap(valueMap(segment.Output["visit"])["topCandidate"])
		feature, id := stringValue(top["featureId"]), stringValue(top["placeId"])
		if feature != "" && !seen[feature] {
			seen[feature] = true
			places = append(places, place{feature, id})
		}
	}
	return places
}

type placeOptions struct {
	stateDir, apiKeyFile, browser string
	limit, monthlyLimit           int
	delay                         time.Duration
}

func runPlaces(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("places", stderr)
	var options placeOptions
	flags.StringVar(&options.stateDir, "state-dir", "", "archive and state directory")
	method := flags.String("method", "", "api or browser")
	flags.StringVar(&options.apiKeyFile, "api-key-file", "", "file with the Places API key (method api)")
	flags.StringVar(&options.browser, "browser", "", "Chromium or Chrome program (method browser; default: search PATH)")
	flags.IntVar(&options.limit, "limit", 0, "maximum new places in this run; 0 means all")
	flags.IntVar(&options.monthlyLimit, "monthly-limit", defaultMonthlyMax, "maximum API requests in a calendar month")
	flags.DurationVar(&options.delay, "delay", 0, "wait time between places (default: 50ms api, 2.5s browser)")
	importCache := flags.String("import-cache", "", "copy the answers of an existing cache")
	if status, ok := parseFlags(flags, args, &options.stateDir); !ok {
		return status
	}
	if *method != "api" && *method != "browser" {
		return fail(stderr, "places needs -method api or -method browser")
	}
	if options.limit < 0 || options.monthlyLimit < 0 || options.delay < 0 {
		return fail(stderr, "-limit, -monthly-limit and -delay must not be negative")
	}
	rows, err := readCurrent(options.stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	cachePath := filepath.Join(options.stateDir, "place_cache_"+*method+".json")
	if *importCache != "" {
		if err := importPlaces(*importCache, cachePath); err != nil {
			return fail(stderr, err)
		}
	}
	known, err := loadPlaceCache(options.stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	places := visitedPlaces(rows)
	todo := []place{}
	for _, item := range places {
		if !answered(known[item.feature]) {
			todo = append(todo, item)
		}
	}
	fmt.Fprintf(stderr, "%d distinct places; %d cached; %d to resolve\n", len(places), len(places)-len(todo), len(todo))
	if options.limit > 0 && len(todo) > options.limit {
		todo = todo[:options.limit]
	}
	if len(todo) == 0 {
		return 0
	}
	if *method == "browser" {
		err = resolveWithBrowser(options, cachePath, todo, stderr)
	} else {
		err = resolveWithAPI(options, cachePath, todo, stderr)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

func importPlaces(source, cachePath string) error {
	if _, err := os.Stat(source); err != nil {
		return fmt.Errorf("cannot read the imported cache")
	}
	imported, err := readPlaceCache(source)
	if err != nil {
		return err
	}
	cache, err := readPlaceCache(cachePath)
	if err != nil {
		return err
	}
	for feature, record := range imported {
		if !answered(cache[feature]) && record != nil {
			cache[feature] = record
		}
	}
	return writePlaceCache(cachePath, cache)
}

type requestCount struct {
	Month    string `json:"month"`
	Requests int    `json:"requests"`
}

// countRequest counts one API request before it is sent. It returns false
// when the limit of the month is reached.
func countRequest(stateDir string, limit int) (bool, error) {
	pacific, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return false, fmt.Errorf("cannot load the Pacific time zone")
	}
	path := filepath.Join(stateDir, placesCountFile)
	var count requestCount
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if json.Unmarshal(data, &count) != nil {
			return false, fmt.Errorf("%s is not valid JSON", placesCountFile)
		}
	case !os.IsNotExist(err):
		return false, fmt.Errorf("cannot read %s", placesCountFile)
	}
	if month := currentTime().In(pacific).Format("2006-01"); count.Month != month {
		count = requestCount{Month: month}
	}
	if count.Requests >= limit {
		return false, nil
	}
	count.Requests++
	data, err = json.Marshal(count)
	if err != nil {
		return false, err
	}
	return true, writeAtomic(path, data, 0600)
}

func readAPIKey(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("the Places API needs -api-key-file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cannot read the Places API key file")
	}
	key := strings.TrimSpace(string(data))
	if key == "" || strings.ContainsAny(key, " \t\r\n") {
		return "", fmt.Errorf("the Places API key file does not hold one key")
	}
	return key, nil
}

func resolveWithAPI(options placeOptions, cachePath string, todo []place, stderr io.Writer) error {
	key, err := readAPIKey(options.apiKeyFile)
	if err != nil {
		return err
	}
	cache, err := readPlaceCache(cachePath)
	if err != nil {
		return err
	}
	if options.delay == 0 {
		options.delay = defaultAPIDelay
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	started := time.Now()
	failures, inARow := 0, 0
	for index, item := range todo {
		allowed, err := countRequest(options.stateDir, options.monthlyLimit)
		if err != nil {
			return err
		}
		if !allowed {
			fmt.Fprintf(stderr, "monthly limit of %d requests is reached; %d places remain for next month\n", options.monthlyLimit, len(todo)-index)
			break
		}
		record, temporary, err := requestPlace(client, item.id, key)
		if err != nil {
			return fmt.Errorf("Places API stopped: %w", err)
		}
		if temporary != "" {
			failures++
			inARow++
			fmt.Fprintf(stderr, "temporary failure: %s\n", temporary)
			if inARow == maxPlaceFailures {
				return fmt.Errorf("Places API stopped after %d failures in a row; a later run continues", inARow)
			}
		} else {
			inARow = 0
			cache[item.feature] = record
			if err := writePlaceCache(cachePath, cache); err != nil {
				return err
			}
		}
		done := index + 1
		left := len(todo) - done
		eta := time.Since(started) / time.Duration(done) * time.Duration(left)
		fmt.Fprintf(stderr, "resolved %d/%d (%d%%), elapsed %s, ETA ~%s, unresolved %d\n", done, len(todo), 100*done/len(todo),
			time.Since(started).Round(time.Second), eta.Round(time.Second), failures)
		if left > 0 {
			time.Sleep(options.delay)
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d places are not resolved; a later run tries them again", failures)
	}
	return nil
}

// requestPlace returns a final record, or the reason of a temporary failure,
// or an error that stops the run. Messages hold no place and no key.
func requestPlace(client *http.Client, placeID, key string) (map[string]any, string, error) {
	request, err := http.NewRequest(http.MethodGet, placesEndpoint+url.PathEscape(placeID), nil)
	if err != nil {
		return nil, "", fmt.Errorf("cannot make the request")
	}
	request.Header.Set("X-Goog-Api-Key", key)
	request.Header.Set("X-Goog-FieldMask", placesFields)
	response, err := client.Do(request)
	if err != nil {
		return nil, "request failed", nil
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, "request failed", nil
	}
	status := response.StatusCode
	if status == http.StatusOK {
		var answer map[string]any
		if json.Unmarshal(body, &answer) != nil || answer == nil {
			return nil, "invalid answer", nil
		}
		return placeRecord(answer), "", nil
	}
	final := map[string]any{"name": nil, "error": fmt.Sprintf("HTTP %d", status), "final": true, "detail": string(body[:min(len(body), 200)])}
	text := strings.ToLower(string(body))
	switch {
	case strings.Contains(text, "captcha") || strings.Contains(text, "not a robot") || strings.Contains(text, "unusual traffic"):
		return nil, "", fmt.Errorf("CAPTCHA: Google blocked the request")
	case status == http.StatusTooManyRequests || strings.Contains(text, "quota"):
		return nil, "", fmt.Errorf("throttling or quota (HTTP %d)", status)
	case status == http.StatusUnauthorized || status == http.StatusForbidden || strings.Contains(text, "api key") || strings.Contains(text, "api_key"):
		return nil, "", fmt.Errorf("the API key is refused (HTTP %d)", status)
	case status == http.StatusNotFound || (status == http.StatusBadRequest && namesPlaceID(text)):
		return final, "", nil
	case status >= 500 || status == http.StatusBadRequest:
		// An unclear HTTP 400 counts for this place only.
		return nil, fmt.Sprintf("HTTP %d", status), nil
	default:
		return nil, "", fmt.Errorf("unexpected HTTP status %d", status)
	}
}

// placeRecord is the port of place_names.py. The record also keeps the complete
// answer.
func placeRecord(answer map[string]any) map[string]any {
	types := answer["types"]
	if types == nil {
		types = []any{}
	}
	record := map[string]any{
		"name": textOf(answer["displayName"]), "address": answer["formattedAddress"],
		"category": textOf(answer["primaryTypeDisplayName"]), "types": types,
		"businessStatus": answer["businessStatus"], "response": answer,
	}
	components, _ := answer["addressComponents"].([]any)
	for _, raw := range components {
		component := valueMap(raw)
		kinds := map[string]bool{}
		list, _ := component["types"].([]any)
		for _, kind := range list {
			kinds[stringValue(kind)] = true
		}
		switch {
		case kinds["country"]:
			record["country"] = component["longText"]
			record["countryCode"] = component["shortText"]
		case (kinds["locality"] || kinds["postal_town"]) && record["town"] == nil:
			record["town"] = component["longText"]
		case kinds["administrative_area_level_1"]:
			record["adminArea"] = component["longText"]
		case kinds["postal_code"]:
			record["postalCode"] = component["longText"]
		}
	}
	if record["town"] == nil {
		record["town"] = record["adminArea"]
	}
	return record
}

func textOf(value any) any { return valueMap(value)["text"] }

// findProgram looks next to this program, then on PATH.
func findProgram(name string) (string, error) {
	if executable, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(executable), name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("cannot find %s next to gmaps-timeline-sync or on PATH", name)
	}
	return path, nil
}

func findBrowser(chosen string) (string, error) {
	if chosen != "" {
		return chosen, nil
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("cannot find Chromium or Chrome; use -browser PATH")
}

// resolveWithBrowser starts gmaps-timeline-places, which saves each answer in
// the cache.
func resolveWithBrowser(options placeOptions, cachePath string, todo []place, stderr io.Writer) error {
	program, err := findProgram(browserProgramName)
	if err != nil {
		return err
	}
	browser, err := findBrowser(options.browser)
	if err != nil {
		return err
	}
	arguments := []string{"--cache", cachePath, "--start-browser", browser,
		"--consent-file", filepath.Join(options.stateDir, "consent_cookies.txt")}
	if options.delay > 0 {
		arguments = append(arguments, "--delay", strconv.FormatInt(options.delay.Milliseconds(), 10))
	}
	var features strings.Builder
	for _, item := range todo {
		features.WriteString(item.feature + "\n")
	}
	command := exec.Command(program, arguments...)
	command.Stdin = strings.NewReader(features.String())
	command.Stdout, command.Stderr = stderr, stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("the browser search for names stopped (%v)", err)
	}
	return nil
}
