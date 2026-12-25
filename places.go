package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata" // the monthly count uses the Pacific time of Google
)

// The cache is an object with one record for each feature id, in the format of
// timeline-export. Only final answers are saved, so a place with a record is
// never asked again.
const placeCacheFile = "place_cache_api.json"

const (
	placesFields      = "displayName,formattedAddress,addressComponents,primaryTypeDisplayName,types,businessStatus"
	placesCountFile   = "places_api_requests.json"
	maxPlaceFailures  = 5
	maxUnclearStart   = 20
	defaultMonthlyMax = 4900
	// The places with an unclear answer, each with the month of its last try.
	// The cache holds final answers only.
	placesUnclearFile = "places_unclear.json"
	unclearAnswer     = "unclear HTTP 400"
	placesDelay       = 50 * time.Millisecond
)

var placesEndpoint = testEndpoint("GMAPS_TIMELINE_PLACES_URL", "https://places.googleapis.com/v1/places/")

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

func runPlaces(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("places", stderr)
	stateDir := flags.String("state-dir", "", "archive and state directory")
	apiKeyFile := flags.String("api-key-file", "", "file with the Places API key")
	monthlyLimit := flags.Int("monthly-limit", defaultMonthlyMax, "maximum API requests in a calendar month")
	if status, ok := parseFlags(flags, args, stateDir); !ok {
		return status
	}
	if *monthlyLimit < 0 {
		return fail(stderr, "-monthly-limit must not be negative")
	}
	rows, err := readCurrent(*stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	cache, err := readPlaceCache(filepath.Join(*stateDir, placeCacheFile))
	if err != nil {
		return fail(stderr, err)
	}
	unclear, err := readUnclear(*stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	month, err := pacificMonth()
	if err != nil {
		return fail(stderr, err)
	}
	places := visitedPlaces(rows)
	todo := []place{}
	cached := 0
	for _, item := range places {
		switch {
		case cache[item.feature] != nil:
			cached++
		case unclear[item.feature] != month:
			todo = append(todo, item)
		}
	}
	fmt.Fprintf(stderr, "%d distinct places; %d cached; %d to resolve\n", len(places), cached, len(todo))
	if waiting := len(places) - cached - len(todo); waiting > 0 {
		fmt.Fprintf(stderr, "%d places had an unclear answer; they are tried again next month\n", waiting)
	}
	if len(todo) == 0 {
		return 0
	}
	if err := resolvePlaces(*stateDir, *apiKeyFile, *monthlyLimit, cache, unclear, month, todo, stderr); err != nil {
		return fail(stderr, err)
	}
	return 0
}

type requestCount struct {
	Month    string `json:"month"`
	Requests int    `json:"requests"`
}

// pacificMonth is the calendar month of Google.
func pacificMonth() (string, error) {
	pacific, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return "", fmt.Errorf("cannot load the Pacific time zone")
	}
	return currentTime().In(pacific).Format("2006-01"), nil
}

func readUnclear(stateDir string) (map[string]string, error) {
	unclear := map[string]string{}
	data, err := os.ReadFile(filepath.Join(stateDir, placesUnclearFile))
	if os.IsNotExist(err) {
		return unclear, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", placesUnclearFile)
	}
	if err := json.Unmarshal(data, &unclear); err != nil || unclear == nil {
		return nil, fmt.Errorf("%s is not valid JSON", placesUnclearFile)
	}
	return unclear, nil
}

// countRequest counts one API request before it is sent. It returns false
// when the limit of the month is reached.
func countRequest(stateDir string, limit int) (bool, error) {
	month, err := pacificMonth()
	if err != nil {
		return false, err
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
	if count.Month != month {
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

// resolvePlaces asks each place one time and saves the cache after each answer.
func resolvePlaces(stateDir, apiKeyFile string, monthlyLimit int, cache map[string]map[string]any, unclear map[string]string, month string, todo []place, stderr io.Writer) error {
	key, err := readAPIKey(apiKeyFile)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	started := time.Now()
	failures, inARow, unclearCount, answers := 0, 0, 0, 0
	saveUnclear := func() error {
		data, err := json.Marshal(unclear)
		if err != nil {
			return err
		}
		return writeAtomic(filepath.Join(stateDir, placesUnclearFile), data, 0600)
	}
	for index, item := range todo {
		allowed, err := countRequest(stateDir, monthlyLimit)
		if err != nil {
			return err
		}
		if !allowed {
			fmt.Fprintf(stderr, "monthly limit of %d requests is reached; %d places remain for next month\n", monthlyLimit, len(todo)-index)
			break
		}
		record, temporary, err := requestPlace(client, item.id, key)
		if err != nil {
			return fmt.Errorf("Places API stopped: %w", err)
		}
		if temporary == unclearAnswer {
			// It concerns this place only, and costs a request: not each day.
			unclearCount++
			unclear[item.feature] = month
			if answers == 0 && unclearCount == maxUnclearStart {
				// Not one good answer: the request is wrong, not the places. Nothing is noted.
				return fmt.Errorf("Places API stopped: the first %d answers are all unclear (HTTP 400)", unclearCount)
			}
			if answers > 0 {
				if err := saveUnclear(); err != nil {
					return err
				}
			}
		} else if temporary != "" {
			failures++
			inARow++
			fmt.Fprintf(stderr, "temporary failure: %s\n", temporary)
			if inARow == maxPlaceFailures {
				return fmt.Errorf("Places API stopped after %d failures in a row; a later run continues", inARow)
			}
		} else {
			inARow = 0
			answers++
			cache[item.feature] = record
			if err := writePlaceCache(filepath.Join(stateDir, placeCacheFile), cache); err != nil {
				return err
			}
		}
		done := index + 1
		left := len(todo) - done
		eta := time.Since(started) / time.Duration(done) * time.Duration(left)
		fmt.Fprintf(stderr, "resolved %d/%d (%d%%), elapsed %s, ETA ~%s, unresolved %d\n", done, len(todo), 100*done/len(todo),
			time.Since(started).Round(time.Second), eta.Round(time.Second), failures)
		if left > 0 {
			time.Sleep(placesDelay)
		}
	}
	if unclearCount > 0 {
		if err := saveUnclear(); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "%d places had an unclear answer; they are tried again next month\n", unclearCount)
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
	final := map[string]any{"name": nil, "error": fmt.Sprintf("HTTP %d", status), "detail": string(body[:min(len(body), 200)])}
	text := strings.ToLower(string(body))
	switch {
	case status == http.StatusTooManyRequests || strings.Contains(text, "quota"):
		return nil, "", fmt.Errorf("throttling or quota (HTTP %d)", status)
	case status == http.StatusUnauthorized || status == http.StatusForbidden || strings.Contains(text, "api key") || strings.Contains(text, "api_key"):
		return nil, "", fmt.Errorf("the API key is refused (HTTP %d)", status)
	case status == http.StatusNotFound || (status == http.StatusBadRequest && namesPlaceID(text)):
		return final, "", nil
	case status == http.StatusBadRequest:
		return nil, unclearAnswer, nil
	case status >= 500:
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
