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

func writeArchive(stateDir string, objects []archiveSnapshot, seen time.Time) error {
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
			Model: object.Model, Hash: hash, FirstSeen: seen, LastSeen: seen})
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
// block: a block that Google sent later is newer.
func readArchive(stateDir string) ([]segmentRow, error) {
	index, err := readArchiveIndex(stateDir)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(index.Entries, func(i, j int) bool { return index.Entries[i].LastSeen.Before(index.Entries[j].LastSeen) })
	rows := map[rowKey]segmentRow{}
	for version, entry := range index.Entries {
		data, err := readArchiveObject(stateDir, entry.Hash)
		if err != nil {
			return nil, err
		}
		// Objects that are not a segment table give no rows.
		parsed, _ := parseSnapshot(data, -1)
		for _, row := range parsed.Rows {
			if row.DatabaseID == 0 {
				row.DatabaseID = entry.DatabaseID
			}
			row.Version = version
			rows[rowKey{row.DatabaseID, row.SegmentID}] = row
		}
	}
	return sortedRows(rows), nil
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

// currentView gives one version of each segment id. A copy that came with a
// restored phone is one entry.
func currentView(rows []segmentRow) []segmentRow {
	newest := map[rowKey]segmentRow{}
	for _, row := range rows {
		key := rowKey{segment: row.SegmentID}
		if old, ok := newest[key]; !ok || row.Version >= old.Version {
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

// readCurrent is the view that the exports, the report, and the search for
// names use.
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
