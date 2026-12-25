package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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

func runSync(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("sync", stderr)
	credentialsPath := flags.String("credentials", "", "credentials JSON file")
	stateDir := flags.String("state-dir", "", "archive and state directory")
	outDir := flags.String("out-dir", "", "directory for new data (default: STATE-DIR/out)")
	startValue := flags.String("start", "", "first run: only data after this RFC3339 time")
	settle := flags.Duration("settle", 48*time.Hour, "wait time for corrections of the phone")
	staleAfter := flags.Duration("stale-after", 168*time.Hour, "exit with status 3 when the newest data is older")
	execProgram := flags.String("exec", "", "run PROGRAM FILE after a new file is written")
	rawDir := flags.String("raw", "", "also save the encrypted answers, as received, in this directory")
	var mainDevices listFlag
	flags.Var(&mainDevices, "main-device", "start of the model name of a device with priority (repeatable)")
	if status, ok := parseFlags(flags, args, stateDir); !ok {
		return status
	}
	if *credentialsPath == "" {
		return fail(stderr, "sync needs -credentials FILE")
	}
	if *settle < 0 || *staleAfter < 0 {
		return fail(stderr, "-settle and -stale-after must not be negative")
	}
	if *settle > maxSettle {
		return fail(stderr, "-settle must not be more than 336h (14 days): older entries always go out")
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
	if *rawDir != "" {
		for page, body := range received.Raw {
			name := fmt.Sprintf("%s-page-%d.grpc", now.UTC().Format("20060102T150405Z"), page+1)
			if err := writeAtomic(filepath.Join(*rawDir, name), body, 0600); err != nil {
				return fail(stderr, err)
			}
		}
	}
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
	result, err := prepareSegments(downloadRows(received.Snapshots), archived, state, start, now, *settle, mainDevices)
	if err != nil {
		return fail(stderr, err)
	}
	// The file of a failed -exec has data that comes again now.
	failedExec := filepath.Join(*stateDir, "failed-exec")
	if err := removeFailedOutput(failedExec); err != nil {
		return fail(stderr, err)
	}
	printStats(stdout, result)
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
	if !result.Newest.IsZero() && result.Newest.Before(now.Add(-*staleAfter)) {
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

func printStats(writer io.Writer, result runResult) {
	ids := make([]uint64, 0, len(result.Stats))
	for id := range result.Stats {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		stats := result.Stats[id]
		newest := "none"
		if !stats.Newest.IsZero() {
			newest = stats.Newest.UTC().Format(time.DateOnly)
		}
		fmt.Fprintf(writer, "device model=%s segments=%d newest=%s new=%d held=%d\n", logModel(stats.Model), stats.Total, newest, stats.New, stats.Held)
	}
	fmt.Fprintf(writer, "output segments=%d devices=%d\n", len(result.Output), len(result.Stats))
}
