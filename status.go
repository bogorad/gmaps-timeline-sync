package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

func runStatus(args []string, stdout, stderr io.Writer) int {
	flags := newFlags("status", stderr)
	stateDir := flags.String("state-dir", "", "archive and state directory")
	if status, ok := parseFlags(flags, args, stateDir); !ok {
		return status
	}
	rows, err := readArchive(*stateDir)
	if err != nil {
		return fail(stderr, err)
	}
	if len(rows) == 0 {
		return fail(stderr, "no archived entries: run sync first")
	}
	segments, failed := decodeAll(rows)
	warnUndecoded(stderr, failed)
	type summary struct {
		model         string
		count         int
		first, newest time.Time
	}
	devices := map[uint64]*summary{}
	for _, segment := range segments {
		item := devices[segment.DatabaseID]
		if item == nil {
			item = &summary{first: segment.Start}
			devices[segment.DatabaseID] = item
		}
		if segment.Model != "" {
			item.model = segment.Model
		}
		item.count++
		if segment.Start.Before(item.first) {
			item.first = segment.Start
		}
		if segment.End.After(item.newest) {
			item.newest = segment.End
		}
	}
	ids := make([]uint64, 0, len(devices))
	for id := range devices {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		item := devices[id]
		fmt.Fprintf(stdout, "database=%d model=%s entries=%d first=%s newest=%s\n", id, logModel(item.model),
			item.count, item.first.UTC().Format(time.DateOnly), item.newest.UTC().Format(time.DateOnly))
	}
	return 0
}

func logModel(model string) string {
	if model == "" {
		return "unknown"
	}
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(model)
}

func warnUndecoded(stderr io.Writer, failed int) {
	if failed > 0 {
		fmt.Fprintf(stderr, "warning: %d entries could not be decoded; they stay in the archive\n", failed)
	}
}
