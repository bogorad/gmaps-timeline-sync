package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func runExport(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("export", stderr)
	stateDir := flags.String("state-dir", "", "archive and state directory")
	format := flags.String("format", "segments", "segments, full, or sqlite")
	includeDeleted := flags.Bool("include-deleted", false, "include entries marked as deleted")
	output := flags.String("o", "", "output file (default: standard output)")
	if status, ok := parseFlags(flags, args, stateDir); !ok {
		return status
	}
	if *format != "segments" && *format != "full" && *format != "sqlite" {
		return fail(stderr, "format must be segments, full, or sqlite")
	}
	toStdout := *output == "" || *output == "-"
	if *format == "sqlite" && toStdout {
		return fail(stderr, "sqlite export needs -o FILE")
	}
	rows, err := readCurrent(*stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	if *format == "sqlite" {
		if !*includeDeleted {
			rows = slices.DeleteFunc(rows, func(row segmentRow) bool { return row.Superseded || rowIsDeleted(row) })
		}
		if err := writeSQLite(*output, rows); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	segments, failed := exportSegments(rows, *includeDeleted)
	warnUndecoded(stderr, failed)
	document := map[string]any{"semanticSegments": segments}
	if *format == "full" {
		cache, err := loadPlaceCache(*stateDir)
		if err != nil {
			return fail(stderr, err)
		}
		document = buildFull(segments, cache)
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fail(stderr, "cannot encode export")
	}
	data = append(data, '\n')
	if toStdout {
		_, err = stdout.Write(data)
	} else {
		err = writeAtomic(*output, data, 0600)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

func exportSegments(rows []segmentRow, includeDeleted bool) ([]map[string]any, int) {
	segments, failed := decodeAll(rows)
	selected := selectSegments(segments, includeDeleted, true)
	output := make([]map[string]any, 0, len(selected))
	for _, segment := range selected {
		output = append(output, segment.Output)
	}
	return output, failed
}

func rowIsDeleted(row segmentRow) bool {
	message, err := parseWire(row.Blob)
	if err != nil {
		return false
	}
	deleted, ok := uintField(message, 4)
	return ok && deleted != 0
}

var postalFirst = regexp.MustCompile(`^([A-Za-z]{1,3}[- ]?)?(\d{3,6})\s+(.+)$`)
var postalTrail = regexp.MustCompile(`(?i)^(.*?)[, ]\s*([A-Z]{1,2}\d[A-Z\d]?\s*\d[A-Z][A-Z\d]|\d{3}-\d{4}|[A-Z]{0,2}[- ]?\d{4,6}(?:-\d{4})?)$`)

func parseLocation(address string) map[string]string {
	result := map[string]string{}
	if address == "" {
		return result
	}
	parts := make([]string, 0)
	for _, part := range strings.Split(address, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return result
	}
	result["country"] = parts[len(parts)-1]
	if len(parts) >= 2 {
		candidate := parts[len(parts)-2]
		if match := postalFirst.FindStringSubmatch(candidate); match != nil {
			result["postalCode"] = match[2]
			result["town"] = strings.TrimSpace(match[3])
		} else if match := postalTrail.FindStringSubmatch(candidate); match != nil {
			result["postalCode"] = match[2]
			head := strings.TrimSpace(match[1])
			if utf8.RuneCountInString(head) <= 3 && len(parts) >= 3 {
				result["adminArea"] = head
				result["town"] = parts[len(parts)-3]
			} else if head != "" {
				result["town"] = head
			} else if len(parts) >= 3 {
				result["town"] = parts[len(parts)-3]
			}
		} else {
			result["town"] = candidate
		}
	}
	return result
}

func valueMap(value any) map[string]any {
	if item, ok := value.(map[string]any); ok {
		return item
	}
	return nil
}

// timestamp reads a time of the export. It keeps the UTC offset of the text
// and never uses the time zone of this machine.
func timestamp(value any) time.Time {
	text, _ := value.(string)
	parsed, _ := time.Parse(time.RFC3339Nano, text)
	_, offset := parsed.Zone()
	return parsed.In(time.FixedZone("", offset))
}

func numberValue(value any) float64 {
	switch item := value.(type) {
	case float64:
		return item
	case float32:
		return float64(item)
	case int:
		return float64(item)
	case uint64:
		return float64(item)
	case json.Number:
		value, _ := item.Float64()
		return value
	default:
		return 0
	}
}

var decimalNumber = regexp.MustCompile(`-?\d+\.\d+`)

func latlng(text string) (float64, float64, bool) {
	match := decimalNumber.FindAllString(text, -1)
	if len(match) < 2 {
		return 0, 0, false
	}
	latitude, _ := strconv.ParseFloat(match[0], 64)
	longitude, _ := strconv.ParseFloat(match[1], 64)
	return latitude, longitude, true
}

func round(value float64, places int) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return value
	}
	text := strconv.FormatFloat(value, 'f', places, 64)
	rounded, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return value
	}
	return rounded
}

// buildFull is the port of build_records.py.
func buildFull(segments []map[string]any, cache map[string]map[string]any) map[string]any {
	visits := make([]map[string]any, 0)
	activities := make([]map[string]any, 0)
	paths := make([]map[string]any, 0)
	tripSegments := make([]map[string]any, 0)
	homeTown := ""
	for _, segment := range segments {
		switch {
		case segment["visit"] != nil:
			visit := valueMap(segment["visit"])
			top := valueMap(visit["topCandidate"])
			if top != nil {
				feature := stringValue(top["featureId"])
				if record, ok := cache[feature]; ok && feature != "" {
					if town := addPlace(top, record); town != "" && stringValue(top["semanticType"]) == "HOME" {
						homeTown = town
					}
				}
			}
			visits = append(visits, segment)
		case segment["activity"] != nil:
			activities = append(activities, segment)
		case segment["timelinePath"] != nil:
			paths = append(paths, segment)
		case segment["trip"] != nil:
			tripSegments = append(tripSegments, segment)
		}
	}
	visitIndex, activityIndex := newTimeIndex(startTimes(visits)), newTimeIndex(startTimes(activities))
	points := newTrack(paths)
	tripRecords := make([]map[string]any, 0, len(tripSegments))
	for _, trip := range tripSegments {
		start, end := timestamp(trip["startTime"]), timestamp(trip["endTime"])
		inVisits := pick(visits, visitIndex.within(start, end))
		inActs := pick(activities, activityIndex.within(start, end))
		type dwellEntry struct {
			town, country string
			hours         float64
		}
		dwell := make([]dwellEntry, 0)
		dwellIndex := map[string]int{}
		placeStats := map[string]*placeAggregate{}
		placeOrder := make([]string, 0)
		for _, visit := range inVisits {
			top := valueMap(valueMap(visit["visit"])["topCandidate"])
			location := valueMap(top["placeLocation"])
			hours := timestamp(visit["endTime"]).Sub(timestamp(visit["startTime"])).Hours()
			town := stringValue(location["town"])
			country := stringValue(location["country"])
			if town != "" && town != homeTown {
				key := town + "\x00" + country
				if index, ok := dwellIndex[key]; ok {
					dwell[index].hours += hours
				} else {
					dwellIndex[key] = len(dwell)
					dwell = append(dwell, dwellEntry{town: town, country: country, hours: hours})
				}
			}
			if name := stringValue(top["placeName"]); name != "" {
				aggregate := placeStats[name]
				if aggregate == nil {
					aggregate = &placeAggregate{}
					placeStats[name] = aggregate
					placeOrder = append(placeOrder, name)
				}
				aggregate.town = nil
				if town != "" {
					aggregate.town = town
				}
				aggregate.hours += hours
				aggregate.visits++
			}
		}
		destination := any(nil)
		best := math.Inf(-1)
		for _, item := range dwell {
			if item.hours > best {
				best = item.hours
				if item.country != "" {
					destination = item.town + ", " + item.country
				} else {
					destination = item.town
				}
			}
		}
		kmByMode := map[string]float64{}
		modeOrder := make([]string, 0)
		for _, activity := range inActs {
			item := valueMap(activity["activity"])
			top := valueMap(item["topCandidate"])
			mode := stringValue(top["type"])
			if mode == "" {
				mode = "unknown"
			}
			if _, exists := kmByMode[mode]; !exists {
				modeOrder = append(modeOrder, mode)
			}
			kmByMode[mode] += numberValue(item["distanceMeters"]) / 1000
		}
		totalKm := 0.0
		for _, km := range kmByMode {
			totalKm += km
		}
		startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
		endDay := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
		days := int(endDay.Sub(startDay)/(24*time.Hour)) + 1
		names := append([]string(nil), placeOrder...)
		sort.SliceStable(names, func(i, j int) bool { return placeStats[names[i]].hours > placeStats[names[j]].hours })
		topPlaces := make([]map[string]any, 0, 5)
		for _, name := range names {
			if len(topPlaces) == 5 {
				break
			}
			item := placeStats[name]
			topPlaces = append(topPlaces, map[string]any{"name": name, "town": item.town, "visits": item.visits, "hours": round(item.hours, 1)})
		}
		track := points.between(start, end)
		modeList := append([]string(nil), modeOrder...)
		sort.SliceStable(modeList, func(i, j int) bool { return kmByMode[modeList[i]] > kmByMode[modeList[j]] })
		domMode := ""
		if len(modeList) > 0 {
			domMode = modeList[0]
		}
		description := dateRange(start, end) + fmt.Sprintf(" · %d day", days)
		if days != 1 {
			description += "s"
		}
		if destination != nil {
			description += fmt.Sprintf(" · %v", destination)
		}
		if totalKm > 0 {
			description += fmt.Sprintf(" · %.0f km (mostly %s)", totalKm, modeShort(domMode))
		}
		description += fmt.Sprintf(" · %d stops", len(inVisits))
		if len(names) > 0 {
			limit := len(names)
			if limit > 3 {
				limit = 3
			}
			description += ": " + strings.Join(names[:limit], ", ")
		}
		kmOutput := map[string]any{}
		for _, mode := range modeList {
			kmOutput[mode] = round(kmByMode[mode], 1)
		}
		stats := map[string]any{"stops": len(inVisits), "distanceKm": round(totalKm, 1), "kmByMode": kmOutput, "trackPoints": len(track)}
		rec := map[string]any{"id": stringValue(valueMap(trip["trip"])["name"]), "startTime": trip["startTime"], "endTime": trip["endTime"], "startDate": start.Format("2006-01-02"), "endDate": end.Format("2006-01-02"), "durationDays": days, "destination": destination, "description": description, "stats": stats, "topPlaces": topPlaces, "track": track}
		tripRecords = append(tripRecords, rec)
		tripBody := valueMap(trip["trip"])
		for _, key := range []string{"startDate", "endDate", "durationDays", "destination", "description", "stats", "topPlaces"} {
			tripBody[key] = rec[key]
		}
	}
	movements := buildMovements(activities, visits, visitIndex, points)
	return map[string]any{"semanticSegments": segments, "trips": tripRecords, "movements": movements}
}

type placeAggregate struct {
	hours  float64
	visits int
	town   any // nil without a town, as in Python
}

func startTimes(segments []map[string]any) []time.Time {
	times := make([]time.Time, len(segments))
	for i, segment := range segments {
		times[i] = timestamp(segment["startTime"])
	}
	return times
}

func pick(segments []map[string]any, items []int) []map[string]any {
	result := make([]map[string]any, len(items))
	for i, item := range items {
		result[i] = segments[item]
	}
	return result
}

// track holds all path points of the export, sorted by time.
type track struct {
	index  timeIndex
	values [][]any // in the order of index
}

func newTrack(paths []map[string]any) track {
	type point struct {
		at    time.Time
		value []any
	}
	points := make([]point, 0)
	for _, pathSegment := range paths {
		base := timestamp(pathSegment["startTime"])
		if base.IsZero() {
			continue
		}
		pathPoints, _ := pathSegment["timelinePath"].([]map[string]any)
		for _, item := range pathPoints {
			latitude, longitude, ok := latlng(stringValue(item["point"]))
			if !ok {
				continue
			}
			offset := int64(0)
			if value := stringValue(item["durationMinutesOffsetFromStartTime"]); value != "" {
				parsed, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					continue
				}
				offset = parsed
			}
			at := base.Add(time.Duration(offset) * time.Minute)
			value := []any{round(latitude, 6), round(longitude, 6), pythonTrackTime(at)}
			points = append(points, point{at: at, value: value})
		}
	}
	sort.SliceStable(points, func(i, j int) bool { return points[i].at.Before(points[j].at) })
	times := make([]time.Time, len(points))
	values := make([][]any, len(points))
	for i, item := range points {
		times[i], values[i] = item.at, item.value
	}
	return track{newTimeIndex(times), values}
}

// between gives the points with start <= time <= end.
func (points track) between(start, end time.Time) [][]any {
	low, high := points.index.firstFrom(start), points.index.firstAfter(end)
	if high <= low {
		return [][]any{}
	}
	return points.values[low:high:high]
}

func pythonTrackTime(value time.Time) string {
	if value.Nanosecond() == 0 {
		return value.Format("2006-01-02T15:04:05-07:00")
	}
	return fmt.Sprintf("%s.%06d%s", value.Format("2006-01-02T15:04:05"), value.Nanosecond()/1000, value.Format("-07:00"))
}

func buildMovements(activities, visits []map[string]any, visitIndex timeIndex, points track) []map[string]any {
	movements := make([]map[string]any, 0, len(activities))
	for _, activitySegment := range activities {
		activity := valueMap(activitySegment["activity"])
		top := valueMap(activity["topCandidate"])
		start, end := timestamp(activitySegment["startTime"]), timestamp(activitySegment["endTime"])
		hours := end.Sub(start).Hours()
		km := numberValue(activity["distanceMeters"]) / 1000
		// The origin is the last visit that began before the start, the
		// destination the first one that began at the end or later.
		var previous, next map[string]any
		if position := visitIndex.firstAfter(start); position > 0 {
			previous = visits[visitIndex.items[position-1]]
		}
		if position := visitIndex.firstFrom(end); position < len(visits) {
			next = visits[visitIndex.items[position]]
		}
		from := briefVisit(previous)
		if from == nil {
			from = coordinateBrief(activity["start"])
		}
		if from == nil {
			from = map[string]any{}
		}
		to := briefVisit(next)
		if to == nil {
			to = coordinateBrief(activity["end"])
		}
		if to == nil {
			to = map[string]any{}
		}
		mode := stringValue(top["type"])
		if mode == "" {
			mode = "unknown"
		}
		description := fmt.Sprintf("%s · %s · %.1f km · %s → %s", formatMinutes(hours), modeShort(mode), km, firstNonEmpty(stringValue(from["name"]), "?"), firstNonEmpty(stringValue(to["name"]), "?"))
		movement := map[string]any{"startTime": activitySegment["startTime"], "endTime": activitySegment["endTime"], "mode": mode, "modeCode": top["typeCode"], "modeProbability": top["probability"], "distanceKm": round(km, 2), "durationMin": int(math.RoundToEven(hours * 60)), "speedKmh": round(func() float64 {
			if hours > 0 {
				return km / hours
			}
			return 0
		}(), 1), "from": from, "to": to, "description": description, "track": points.between(start, end)}
		movements = append(movements, movement)
		activity["from"] = from
		activity["to"] = to
		activity["description"] = description
	}
	return movements
}

func briefVisit(visit map[string]any) map[string]any {
	if visit == nil {
		return nil
	}
	top := valueMap(valueMap(visit["visit"])["topCandidate"])
	location := valueMap(top["placeLocation"])
	result := map[string]any{}
	if value := stringValue(top["placeName"]); value != "" {
		result["name"] = value
	}
	if value := stringValue(location["town"]); value != "" {
		result["town"] = value
	}
	if value := stringValue(location["latLng"]); value != "" {
		result["latLng"] = value
	}
	if value := stringValue(top["semanticType"]); value != "" {
		result["semanticType"] = value
	}
	return result
}

func coordinateBrief(value any) map[string]any {
	location := valueMap(value)
	if location == nil {
		return nil
	}
	coordinate := stringValue(location["latLng"])
	if coordinate == "" {
		return nil
	}
	return map[string]any{"latLng": coordinate}
}

func dateRange(start, end time.Time) string {
	if start.Year() == end.Year() && start.Month() == end.Month() {
		if start.Day() == end.Day() {
			return start.Format("Jan 2, 2006")
		}
		return fmt.Sprintf("%s %d–%d, %d", start.Format("Jan"), start.Day(), end.Day(), start.Year())
	}
	if start.Year() == end.Year() {
		return fmt.Sprintf("%s %d – %s %d, %d", start.Format("Jan"), start.Day(), end.Format("Jan"), end.Day(), start.Year())
	}
	return fmt.Sprintf("%s %d, %d – %s %d, %d", start.Format("Jan"), start.Day(), start.Year(), end.Format("Jan"), end.Day(), end.Year())
}

func formatMinutes(hours float64) string {
	minutes := int(math.RoundToEven(hours * 60))
	if minutes < 60 {
		return fmt.Sprintf("%d min", minutes)
	}
	if minutes%60 == 0 {
		return fmt.Sprintf("%d h", minutes/60)
	}
	return fmt.Sprintf("%d h %d min", minutes/60, minutes%60)
}

func modeShort(mode string) string {
	switch mode {
	case "in passenger vehicle":
		return "car"
	case "flying":
		return "air"
	case "walking":
		return "on foot"
	case "cycling":
		return "by bike"
	default:
		return mode
	}
}

func firstNonEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// addPlace adds the name data of one place to a visit and returns the town.
func addPlace(top, record map[string]any) string {
	address := stringValue(record["address"])
	parsed := parseLocation(address)
	town := firstNonEmpty(stringValue(record["town"]), parsed["town"])
	country := firstNonEmpty(stringValue(record["country"]), parsed["country"])
	postalCode := firstNonEmpty(stringValue(record["postalCode"]), parsed["postalCode"])
	for key, value := range map[string]string{"placeName": stringValue(record["name"]), "placeAddress": address,
		"placeCategory": stringValue(record["category"])} {
		if value != "" {
			top[key] = value
		}
	}
	// A closed or moved place says so.
	if status := stringValue(record["businessStatus"]); status != "" && status != "OPERATIONAL" {
		top["placeBusinessStatus"] = status
	}
	if match, ok := record["ftidMatch"].(bool); ok && !match && stringValue(record["name"]) != "" {
		top["placeIdMatch"] = false
	}
	if town == "" && country == "" {
		return town
	}
	location := valueMap(top["placeLocation"])
	if location == nil {
		location = map[string]any{}
		top["placeLocation"] = location
	}
	for key, value := range map[string]string{"town": town, "country": country, "postalCode": postalCode} {
		if value != "" {
			location[key] = value
		}
	}
	return town
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}
