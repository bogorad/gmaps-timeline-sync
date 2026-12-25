package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

type listFlag []string

func (list *listFlag) String() string { return strings.Join(*list, ",") }
func (list *listFlag) Set(value string) error {
	if value == "" {
		return fmt.Errorf("empty value")
	}
	*list = append(*list, value)
	return nil
}

// hoursFlag is a duration whose error message says which unit to use: Go has
// no days.
type hoursFlag time.Duration

func (d *hoursFlag) String() string { return time.Duration(*d).String() }
func (d *hoursFlag) Set(value string) error {
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fmt.Errorf("the unit is hours, such as 168h")
	}
	*d = hoursFlag(parsed)
	return nil
}

func runSync(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("sync", stderr)
	credentialsPath := flags.String("credentials", "", "credentials JSON file")
	stateDir := flags.String("state-dir", "", "archive and state directory")
	outDir := flags.String("out-dir", "", "directory for new data (default: STATE-DIR/out)")
	startValue := flags.String("start", "", "first run: only data after this RFC3339 time")
	staleAfter := hoursFlag(168 * time.Hour)
	flags.Var(&staleAfter, "stale-after", "exit with status 3 when the newest data is older")
	execProgram := flags.String("exec", "", "run PROGRAM FILE after a new file is written")
	var mainDevices listFlag
	flags.Var(&mainDevices, "main-device", "start of the model name of a device with priority (repeatable)")
	if status, ok := parseFlags(flags, args, stateDir); !ok {
		return status
	}
	if *credentialsPath == "" {
		return fail(stderr, "sync needs -credentials FILE")
	}
	if staleAfter < 0 {
		return fail(stderr, "-stale-after must not be negative")
	}
	var start time.Time
	if *startValue != "" {
		parsed, err := time.Parse(time.RFC3339, *startValue)
		if err != nil {
			return fail(stderr, "start is not a valid RFC3339 time")
		}
		start = parsed
	}
	if *outDir == "" {
		*outDir = filepath.Join(*stateDir, "out")
	}
	creds, key, err := readCredentials(*credentialsPath)
	if err != nil {
		return fail(stderr, err)
	}
	statePath := filepath.Join(*stateDir, "state.json")
	state, err := loadState(statePath)
	if err != nil {
		return fail(stderr, err)
	}
	now := currentTime()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	token, err := oauthToken(ctx, creds)
	if err != nil {
		return fail(stderr, err)
	}
	received, downloadErr := download(ctx, token, key, now)
	// Save what arrived before any rule, also after a failed download.
	if len(received.Envelope) > 0 {
		received.Archive = append(received.Archive, archiveObject{Data: received.Envelope, Envelope: true})
	}
	if err := writeArchive(*stateDir, received.Archive, now); err != nil {
		return fail(stderr, err)
	}
	if downloadErr != nil {
		return fail(stderr, downloadErr)
	}
	warnings, err := checkMissingBlocks(received.Blocks, received.Snapshots, state, start)
	if err != nil {
		return fail(stderr, err)
	}
	if warnings > 0 {
		fmt.Fprintf(stderr, "warning: %d old backup block(s) are missing\n", warnings)
	}
	archived, err := readArchive(*stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	result, err := prepareSegments(downloadRows(received.Snapshots), archived, state, start, now, mainDevices)
	if err != nil {
		return fail(stderr, err)
	}
	// The file of a failed -exec has data that comes again now.
	failedExec := filepath.Join(*stateDir, "failed-exec")
	if err := removeFailedOutput(failedExec); err != nil {
		return fail(stderr, err)
	}
	printDevices(stdout, archived, result)
	if len(result.Output) == 0 {
		fmt.Fprintln(stdout, "nothing new")
	} else {
		first, last := outputDateRange(result.Output)
		name := fmt.Sprintf("Timeline-%s-%s-%s.json", first, last, now.UTC().Format("20060102T150405Z"))
		data, err := json.Marshal(map[string]any{"semanticSegments": result.Output})
		if err != nil {
			return fail(stderr, "cannot encode output")
		}
		path := filepath.Join(*outDir, name)
		if err := writeAtomic(path, data, 0600); err != nil {
			return fail(stderr, err)
		}
		if *execProgram != "" {
			command := exec.Command(*execProgram, path)
			command.Stdout, command.Stderr = stderr, stderr
			if err := command.Run(); err != nil {
				absolute, absErr := filepath.Abs(path)
				if absErr == nil {
					absErr = writeAtomic(failedExec, []byte(absolute), 0600)
				}
				if absErr != nil {
					fmt.Fprintln(stderr, "cannot record the file of the failed program")
				}
				return fail(stderr, fmt.Sprintf("the -exec program failed (%v); the state is not saved, so the next run gives the same data again", err))
			}
		}
	}
	stateData, err := json.MarshalIndent(result.State, "", "  ")
	if err != nil {
		return fail(stderr, "cannot encode state")
	}
	if err := writeAtomic(statePath, stateData, 0600); err != nil {
		return fail(stderr, err)
	}
	if !result.Newest.IsZero() && result.Newest.Before(now.Add(-time.Duration(staleAfter))) {
		fmt.Fprintf(stderr, "the phone has sent no backup since %s: check Google Maps > Timeline > cloud symbol > Backup\n", result.Newest.UTC().Format(time.DateOnly))
		return 3
	}
	return 0
}

// removeFailedOutput deletes the file that the marker names, if the -exec
// program left it there, and then the marker.
func removeFailedOutput(marker string) error {
	data, err := os.ReadFile(marker)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot read the record of the failed -exec program")
	}
	path := string(data)
	if ours, _ := filepath.Match("Timeline-*.json", filepath.Base(path)); ours {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("cannot remove the file of the failed -exec program")
		}
	}
	return os.Remove(marker)
}

// downloadRows gives the rows of one download, one for each device and
// segment id.
func downloadRows(snapshots []snapshot) []segmentRow {
	rows := map[rowKey]segmentRow{}
	for _, item := range snapshots {
		for _, row := range item.Rows {
			rows[rowKey{row.DatabaseID, row.SegmentID}] = row
		}
	}
	return sortedRows(rows)
}

func outputDateRange(output []map[string]any) (string, string) {
	dates := make([]string, 0, 2*len(output))
	for _, segment := range output {
		for _, key := range []string{"startTime", "endTime"} {
			if value, ok := segment[key].(string); ok && len(value) >= 10 {
				dates = append(dates, value[:10])
			}
		}
	}
	if len(dates) == 0 {
		return "unknown", "unknown"
	}
	sort.Strings(dates)
	return dates[0], dates[len(dates)-1]
}

// printDevices shows each device of the archive, also one that Google no longer
// sends, and what this run does with its entries.
func printDevices(writer io.Writer, archived []segmentRow, result runResult) {
	type device struct {
		model         string
		entries       int
		first, newest int64
	}
	devices := map[uint64]*device{}
	ids := []uint64{}
	for _, row := range archived {
		item := devices[row.DatabaseID]
		if item == nil {
			item = &device{model: "unknown", first: row.Start}
			devices[row.DatabaseID] = item
			ids = append(ids, row.DatabaseID)
		}
		if row.Model != "" {
			item.model = strings.NewReplacer("\n", " ", "\r", " ").Replace(row.Model)
		}
		item.entries++
		item.first = min(item.first, row.Start)
		item.newest = max(item.newest, row.End)
	}
	slices.Sort(ids)
	date := func(seconds int64) string { return time.Unix(seconds, 0).UTC().Format(time.DateOnly) }
	for _, id := range ids {
		item := devices[id]
		var stats runStats
		if found := result.Stats[id]; found != nil {
			stats = *found
		}
		fmt.Fprintf(writer, "device database=%d model=%s entries=%d first=%s newest=%s new=%d held=%d\n",
			id, item.model, item.entries, date(item.first), date(item.newest), stats.New, stats.Held)
	}
	fmt.Fprintf(writer, "output segments=%d devices=%d\n", len(result.Output), len(devices))
}
