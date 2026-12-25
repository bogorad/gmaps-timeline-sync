package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

type moveRecord struct {
	Start string
	End   string
	Hours float64
	KM    float64
	Mode  string
	Code  any
	KMH   float64
}

type tripRecord struct{ Start, End string }

func runReport(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("report", stderr)
	stateDir := flags.String("state-dir", "", "archive and state directory")
	showTrips := flags.Bool("trips", false, "also show each trip")
	asJSON := flags.Bool("json", false, "write JSON for programs")
	if status, ok := parseFlags(flags, args, stateDir); !ok {
		return status
	}
	rows, err := readCurrent(*stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	segments, failed := decodeAll(rows)
	warnUndecoded(stderr, failed)
	moves, trips := reportInput(selectSegments(segments, false, true))
	if *asJSON {
		output := map[string]any{
			"totalKm":    round(sumKM(moves), 1),
			"totalHours": round(sumHours(moves), 1),
			"byMode":     reportModes(moves),
		}
		data, _ := json.MarshalIndent(output, "", "  ")
		fmt.Fprintln(stdout, string(data))
		return 0
	}
	if len(moves) == 0 {
		fmt.Fprintln(stdout, "no activity segments found")
		return 0
	}
	totalKM, totalHours := sumKM(moves), sumHours(moves)
	minDate, maxDate := "", ""
	for _, move := range moves {
		if minDate == "" || move.Start[:10] < minDate {
			minDate = move.Start[:10]
		}
		if move.End[:10] > maxDate {
			maxDate = move.End[:10]
		}
	}
	fmt.Fprintf(stdout, "TRAVEL-MODE ANALYSIS   %s → %s\n", minDate, maxDate)
	fmt.Fprintf(stdout, "%d moves · %s km · %.0f h in motion\n\n", len(moves), commas(totalKM), totalHours)
	modes, modeStats := aggregateMoves(moves)
	sort.SliceStable(modes, func(i, j int) bool { return modeStats[modes[i]].KM > modeStats[modes[j]].KM })
	fmt.Fprintf(stdout, "%-22s %6s %9s %6s %7s %9s\n", "mode", "moves", "km", "% km", "time", "med km/h")
	for _, mode := range modes {
		item := modeStats[mode]
		percent := 0.0
		if totalKM > 0 {
			percent = 100 * item.KM / totalKM
		}
		fmt.Fprintf(stdout, "%-22s %6d %9s %5.0f%% %7s %9.1f\n", mode, item.N, commas(item.KM), percent, formatDuration(item.Hours), median(item.Speeds))
	}
	fmt.Fprintln(stdout, "\nLONGEST JOURNEYS")
	sorted := append([]moveRecord(nil), moves...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].KM > sorted[j].KM })
	for index, move := range sorted {
		if index == 8 {
			break
		}
		fmt.Fprintf(stdout, "  %s  %6s km  %5.0f km/h  %-22s %s\n", move.Start[:10], commas(move.KM), move.KMH, move.Mode, formatDuration(move.Hours))
	}
	bad := make([]moveRecord, 0)
	for _, move := range moves {
		low, high := plausible(move.Mode)
		if move.KMH > 0 && (move.KMH < low || move.KMH > high) {
			bad = append(bad, move)
		}
	}
	fmt.Fprintf(stdout, "\nSPEED CROSS-CHECK: %d/%d moves outside their mode's plausible band\n", len(bad), len(moves))
	sort.SliceStable(bad, func(i, j int) bool { return bad[i].KMH > bad[j].KMH })
	for index, move := range bad {
		if index == 6 {
			break
		}
		code := "None" // as travel_mode.py prints a missing code
		if move.Code != nil {
			code = fmt.Sprint(move.Code)
		}
		fmt.Fprintf(stdout, "  %s  %-22s %5.0f km/h  (%.0f km / %s)  code=%s\n", move.Start[:10], move.Mode, move.KMH, move.KM, formatDuration(move.Hours), code)
	}
	if *showTrips && len(trips) > 0 {
		fmt.Fprintln(stdout, "\nPER-TRIP MODE BREAKDOWN")
		for _, trip := range trips {
			start, end := timestamp(trip.Start), timestamp(trip.End)
			insideMoves := make([]moveRecord, 0)
			for _, move := range moves {
				at := timestamp(move.Start)
				if !at.Before(start) && !at.After(end) {
					insideMoves = append(insideMoves, move)
				}
			}
			if len(insideMoves) == 0 {
				continue
			}
			by := map[string]float64{}
			modes := []string{}
			for _, move := range insideMoves {
				if _, ok := by[move.Mode]; !ok {
					modes = append(modes, move.Mode)
				}
				by[move.Mode] += move.KM
			}
			sort.SliceStable(modes, func(i, j int) bool { return by[modes[i]] > by[modes[j]] })
			parts := make([]string, 0, len(modes))
			total := 0.0
			for _, mode := range modes {
				total += by[mode]
				parts = append(parts, fmt.Sprintf("%s %.0fkm", mode, by[mode]))
			}
			fmt.Fprintf(stdout, "  %s→%s  %.0fkm: %s\n", trip.Start[:10], trip.End[:10], total, strings.Join(parts, ", "))
		}
	}
	return 0
}

func reportInput(segments []decodedSegment) ([]moveRecord, []tripRecord) {
	moves := make([]moveRecord, 0)
	trips := make([]tripRecord, 0)
	for _, segment := range segments {
		if activity, ok := segment.Output["activity"].(map[string]any); ok {
			top, _ := activity["topCandidate"].(map[string]any)
			hours := segment.End.Sub(segment.Start).Hours()
			km := numberValue(activity["distanceMeters"]) / 1000
			kmh := 0.0
			if hours > 0 {
				kmh = km / hours
			}
			moves = append(moves, moveRecord{Start: segment.Output["startTime"].(string), End: segment.Output["endTime"].(string), Hours: hours, KM: km, Mode: firstNonEmpty(stringValue(top["type"]), "unknown"), Code: top["typeCode"], KMH: kmh})
		} else if segment.Trip {
			trips = append(trips, tripRecord{Start: segment.Output["startTime"].(string), End: segment.Output["endTime"].(string)})
		}
	}
	return moves, trips
}

type modeRecord struct {
	N         int
	KM, Hours float64
	Speeds    []float64
}

// aggregateMoves also returns the modes in the order of their first move.
func aggregateMoves(moves []moveRecord) ([]string, map[string]*modeRecord) {
	result := map[string]*modeRecord{}
	order := []string{}
	for _, move := range moves {
		item := result[move.Mode]
		if item == nil {
			item = &modeRecord{}
			result[move.Mode] = item
			order = append(order, move.Mode)
		}
		item.N++
		item.KM += move.KM
		item.Hours += move.Hours
		if move.KMH > 0 {
			item.Speeds = append(item.Speeds, move.KMH)
		}
	}
	return order, result
}

func reportModes(moves []moveRecord) map[string]map[string]any {
	result := map[string]map[string]any{}
	_, stats := aggregateMoves(moves)
	for mode, item := range stats {
		result[mode] = map[string]any{"moves": item.N, "km": round(item.KM, 1), "hours": round(item.Hours, 1), "medianKmh": round(median(item.Speeds), 1)}
	}
	return result
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 0 {
		return (sorted[mid-1] + sorted[mid]) / 2
	}
	return sorted[mid]
}

func plausible(mode string) (float64, float64) {
	switch mode {
	case "walking":
		return 0, 12
	case "running":
		return 4, 22
	case "cycling":
		return 4, 45
	case "in passenger vehicle":
		return 3, 170
	case "flying":
		return 120, 1100
	case "unknown":
		return 0, 1100
	default:
		return 0, 1e9
	}
}

func formatDuration(hours float64) string {
	if hours >= 1 {
		return fmt.Sprintf("%.0fh", hours)
	}
	return fmt.Sprintf("%.0fm", hours*60)
}

func sumKM(moves []moveRecord) float64 {
	total := 0.0
	for _, move := range moves {
		total += move.KM
	}
	return total
}
func sumHours(moves []moveRecord) float64 {
	total := 0.0
	for _, move := range moves {
		total += move.Hours
	}
	return total
}

func commas(value float64) string {
	text := fmt.Sprintf("%.0f", value)
	sign := ""
	if strings.HasPrefix(text, "-") {
		sign = "-"
		text = text[1:]
	}
	for index := len(text) - 3; index > 0; index -= 3 {
		text = text[:index] + "," + text[index:]
	}
	return sign + text
}
