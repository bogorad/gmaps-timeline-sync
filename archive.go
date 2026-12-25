package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The archive holds each message that Google sent, one file for each content
// hash. It only grows.

type archiveIndexEntry struct {
	ElementID  string    `json:"element_id"`
	DatabaseID uint64    `json:"database_id"`
	Model      string    `json:"model"`
	Hash       string    `json:"hash"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
	Envelope   bool      `json:"envelope,omitempty"`
}

type archiveIndex struct {
	// Entries are in the order of the first time they were seen.
	Entries []archiveIndexEntry `json:"entries"`
}

func archiveDir(stateDir string) string { return filepath.Join(stateDir, "archive") }

func readArchiveIndex(stateDir string) (archiveIndex, error) {
	var index archiveIndex
	data, err := os.ReadFile(filepath.Join(archiveDir(stateDir), "index.json"))
	if os.IsNotExist(err) {
		return index, nil
	}
	if err != nil {
		return index, fmt.Errorf("cannot read archive index")
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return index, fmt.Errorf("archive index is not valid JSON")
	}
	return index, nil
}

func writeArchive(stateDir string, objects []archiveObject, seen time.Time) error {
	if len(objects) == 0 {
		return nil
	}
	index, err := readArchiveIndex(stateDir)
	if err != nil {
		return err
	}
	known := make(map[[2]string]int, len(index.Entries))
	for i, entry := range index.Entries {
		known[[2]string{entry.ElementID, entry.Hash}] = i
	}
	seen = seen.UTC()
	for _, object := range objects {
		sum := sha256.Sum256(object.Data)
		hash := hex.EncodeToString(sum[:])
		file := filepath.Join(archiveDir(stateDir), hash+".pb.gz")
		if _, err := os.Stat(file); os.IsNotExist(err) {
			var compressed bytes.Buffer
			writer := gzip.NewWriter(&compressed)
			_, writeErr := writer.Write(object.Data)
			if closeErr := writer.Close(); writeErr != nil || closeErr != nil {
				return fmt.Errorf("cannot compress archive object")
			}
			if err := writeAtomic(file, compressed.Bytes(), 0600); err != nil {
				return err
			}
		} else if err != nil {
			return fmt.Errorf("cannot inspect archive object")
		}
		key := [2]string{object.ElementID, hash}
		if i, ok := known[key]; ok {
			index.Entries[i].LastSeen = seen
			continue
		}
		known[key] = len(index.Entries)
		index.Entries = append(index.Entries, archiveIndexEntry{ElementID: object.ElementID, DatabaseID: object.DatabaseID,
			Model: object.Model, Hash: hash, FirstSeen: seen, LastSeen: seen,
			Envelope: object.Envelope})
	}
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return fmt.Errorf("cannot encode archive index")
	}
	return writeAtomic(filepath.Join(archiveDir(stateDir), "index.json"), data, 0600)
}

type rowKey struct {
	database uint64
	segment  string
}

// readArchive gives the newest version of each segment of each device, also of
// segments that Google no longer sends. Row.Version grows with the age of the
// element: one that Google sent later is newer. An old entry that a new one of
// the same device replaced is marked as superseded.
func readArchive(stateDir string) ([]segmentRow, error) {
	index, err := readArchiveIndex(stateDir)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(index.Entries, func(i, j int) bool { return index.Entries[i].LastSeen.Before(index.Entries[j].LastSeen) })
	newest := map[string]int{} // the newest version of each block
	for version, entry := range index.Entries {
		newest[blockOf(entry.ElementID)] = version
	}
	rows := map[rowKey]segmentRow{}
	// present has the entries of the newest versions: what Google last sent.
	present := map[rowKey]bool{}
	snapshotTimes := map[uint64]int64{} // newest of each device
	for version, entry := range index.Entries {
		if entry.Envelope {
			continue
		}
		element, err := readArchiveObject(stateDir, entry.Hash)
		if err != nil {
			return nil, err
		}
		// Elements that cannot be read give no rows.
		snapshots, _ := elementSnapshots(element)
		for _, data := range snapshots {
			parsed, _ := parseSnapshot(data, -1)
			snapshotTimes[parsed.DatabaseID] = max(snapshotTimes[parsed.DatabaseID], parsed.Time)
			for _, row := range parsed.Rows {
				if row.DatabaseID == 0 {
					row.DatabaseID = entry.DatabaseID
				}
				row.Version = version
				key := rowKey{row.DatabaseID, row.SegmentID}
				rows[key] = row
				if newest[blockOf(entry.ElementID)] == version {
					present[key] = true
				}
			}
		}
	}
	markSuperseded(rows, present, snapshotTimes)
	return sortedRows(rows), nil
}

// blockOf names the block of an element id "<database>;<table>;<first>;<last>".
// A block spans 1024 row ids; its first and last id can change.
func blockOf(elementID string) string {
	parts := strings.Split(elementID, ";")
	if len(parts) != 4 {
		return elementID
	}
	first, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return elementID
	}
	return fmt.Sprintf("%s;%s;%d", parts[0], parts[1], first/1024)
}

// markSuperseded marks an entry that is gone from the newest version of its
// block, when entries of the same device that Google still sends cover at least
// half of its time. Visits and movements replace each other: a provisional
// drive can become a part of a visit. Paths and trips stay apart. A gone entry
// without such a replacement stays: Google or the phone deleted it, and the
// archive is there for this. newest has the time of the newest snapshot of each
// device; a replaced copy carries it, so that it wins over an older copy of
// another device.
func markSuperseded(rows map[rowKey]segmentRow, present map[rowKey]bool, newest map[uint64]int64) {
	type group struct {
		database uint64
		kind     int
	}
	groupOf := func(row segmentRow) group {
		if row.Type == 2 {
			return group{row.DatabaseID, 1}
		}
		return group{row.DatabaseID, row.Type}
	}
	current := map[group][]span{}
	for key := range present {
		row := rows[key]
		current[groupOf(row)] = append(current[groupOf(row)], span{time.Unix(row.Start, 0), time.Unix(row.End, 0)})
	}
	for key, spans := range current {
		current[key] = union(spans)
	}
	for key, row := range rows {
		if !present[key] && replaces(current[groupOf(row)], time.Unix(row.Start, 0), time.Unix(row.End, 0)) {
			row.Superseded = true
			row.SnapshotTime = newest[row.DatabaseID]
			rows[key] = row
		}
	}
}

func readArchiveObject(stateDir, hash string) ([]byte, error) {
	file, err := os.Open(filepath.Join(archiveDir(stateDir), hash+".pb.gz"))
	if err != nil {
		return nil, fmt.Errorf("cannot open archive object %s", hash)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("archive object %s is damaged", hash)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("archive object %s is damaged", hash)
	}
	return data, nil
}

// newerCopy tells which of two entries with the same segment id counts: the
// one with the newer snapshot of its phone, also for whether it was deleted or
// replaced. With equal times, one that is not replaced, then the newer block.
func newerCopy(a, b segmentRow) bool {
	if a.SnapshotTime != b.SnapshotTime {
		return a.SnapshotTime > b.SnapshotTime
	}
	if a.Superseded != b.Superseded {
		return b.Superseded
	}
	return a.Version >= b.Version
}

// currentView gives one version of each segment id. A copy that came with a
// restored phone is one entry, with the deleted mark of the copy that counts.
func currentView(rows []segmentRow) []segmentRow {
	newest := map[rowKey]segmentRow{}
	for _, row := range rows {
		key := rowKey{segment: row.SegmentID}
		if old, ok := newest[key]; !ok || newerCopy(row, old) {
			newest[key] = row
		}
	}
	return sortedRows(newest)
}

func sortedRows(byKey map[rowKey]segmentRow) []segmentRow {
	rows := make([]segmentRow, 0, len(byKey))
	for _, row := range byKey {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Start != b.Start {
			return a.Start < b.Start
		}
		if a.SegmentID != b.SegmentID {
			return a.SegmentID < b.SegmentID
		}
		return a.DatabaseID < b.DatabaseID
	})
	return rows
}

// readCurrent is the view that the export and the search for names use.
func readCurrent(stateDir string) ([]segmentRow, error) {
	rows, err := readArchive(stateDir)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("no archived entries: run sync first")
	}
	return currentView(rows), nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("cannot create parent directory")
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return fmt.Errorf("cannot create temporary file")
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(mode); err != nil {
		return fmt.Errorf("cannot set file mode")
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("cannot write file")
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("cannot write file")
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("cannot close file")
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("cannot install file")
	}
	return nil
}
