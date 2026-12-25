package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveIsIdempotentAndKeepsChangedVersions(t *testing.T) {
	stateDir := t.TempDir()
	firstRows := []segmentRow{testRow(1, "SyntheticPhone", "archive-segment", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{0}, false))}
	secondRows := []segmentRow{testRow(1, "SyntheticPhone", "archive-segment", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{10}, false))}
	firstData := snapshotBytes(1, "SyntheticPhone", firstRows)
	secondData := snapshotBytes(1, "SyntheticPhone", secondRows)
	if err := writeArchive(stateDir, []archiveSnapshot{{ElementID: "1;semantic_segment_table;1;1024", DatabaseID: 1, Model: "SyntheticPhone", Data: firstData}}, time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(archiveDir(stateDir), "index.json")
	readIndex := func() archiveIndex {
		data, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		var index archiveIndex
		if err := json.Unmarshal(data, &index); err != nil {
			t.Fatal(err)
		}
		return index
	}
	firstIndex := readIndex()
	if len(firstIndex.Entries) != 1 {
		t.Fatal("first archive write did not create one index entry")
	}
	objectPath := filepath.Join(archiveDir(stateDir), firstIndex.Entries[0].Hash+".pb.gz")
	info, err := os.Stat(objectPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("archive object does not have mode 0600")
	}
	object, err := os.Open(objectPath)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(object)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(reader)
	reader.Close()
	object.Close()
	if err != nil || string(decoded) != string(firstData) {
		t.Fatal("archive object did not preserve the complete snapshot")
	}

	if err := writeArchive(stateDir, []archiveSnapshot{{ElementID: "1;semantic_segment_table;1;1024", DatabaseID: 1, Model: "SyntheticPhone", Data: firstData}}, time.Unix(2000, 0)); err != nil {
		t.Fatal(err)
	}
	secondIndex := readIndex()
	if len(secondIndex.Entries) != 1 || secondIndex.Entries[0].FirstSeen != firstIndex.Entries[0].FirstSeen || !secondIndex.Entries[0].LastSeen.Equal(time.Unix(2000, 0)) {
		t.Fatal("repeating an archive object changed its identity or sequence")
	}

	if err := writeArchive(stateDir, []archiveSnapshot{{ElementID: "1;semantic_segment_table;1;1024", DatabaseID: 1, Model: "SyntheticPhone", Data: secondData}}, time.Unix(3000, 0)); err != nil {
		t.Fatal(err)
	}
	thirdIndex := readIndex()
	if len(thirdIndex.Entries) != 2 {
		t.Fatal("changed snapshot did not create a second archive object")
	}
	rows, err := readArchive(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || string(rows[0].Blob) != string(secondRows[0].Blob) {
		t.Fatal("archive current view did not select the newest segment version")
	}
}

func TestDecodeFailureStillArchivesSnapshotBytes(t *testing.T) {
	key := newTestKey(3)
	badSnapshot := []byte{0x0a, 0x80}
	inner := fieldString(1, "type.googleapis.com/google.internal.ExternalDbSync")
	inner = append(inner, fieldBytes(2, fieldBytes(3, badSnapshot))...)
	broken := append(fieldString(2, "1;unknown;1;2"), fieldBytes(3, inner)...)
	unknownInner := append(fieldString(1, "type.googleapis.com/google.internal.SomethingNew"), fieldBytes(2, []byte("new data"))...)
	unknown := append(fieldString(2, "1;new_table;1;2"), fieldBytes(3, unknownInner)...)
	otherKey := testElement(1, 0, "SyntheticPhone", []segmentRow{testRow(1, "SyntheticPhone", "x", 1, 2, 3, []byte{8, 1})}, newTestKey(4), true)
	result := syncResult{Blocks: map[uint64]map[int64]bool{}}
	response, err := parseWire(batchResponse(nil, broken, unknown, otherKey))
	if err != nil {
		t.Fatal(err)
	}
	collectResponse(response, key, &result)
	if result.Err == nil {
		t.Fatal("decode failures were not reported")
	}
	if len(result.Archive) != 3 {
		t.Fatalf("%d of 3 messages reached the archive", len(result.Archive))
	}
	found := map[string]bool{}
	for _, object := range result.Archive {
		found[string(object.Data)] = true
	}
	if !found[string(badSnapshot)] || !found[string(unknownInner)] {
		t.Fatal("bytes were lost after a decode failure or for an unknown type")
	}
	stateDir := t.TempDir()
	if err := writeArchive(stateDir, result.Archive, time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	if rows, err := readArchive(stateDir); err != nil || len(rows) != 0 {
		t.Fatal("messages without rows broke the archive view", err)
	}
}

func TestArchiveKeepsDevicesAndRevertedBlocks(t *testing.T) {
	stateDir := t.TempDir()
	object := func(database uint64, offset uint64) archiveSnapshot {
		rows := []segmentRow{testRow(database, "SyntheticPhone", "one", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{offset}, false))}
		return archiveSnapshot{ElementID: fmt.Sprintf("%d;semantic_segment_table;1;1024", database), DatabaseID: database, Data: snapshotBytes(database, "SyntheticPhone", rows)}
	}
	for step, objects := range [][]archiveSnapshot{{object(1, 1)}, {object(1, 2)}, {object(1, 1), object(2, 3)}} {
		if err := writeArchive(stateDir, objects, time.Unix(int64(1000+step), 0)); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := readArchive(stateDir)
	if err != nil || len(rows) != 2 {
		t.Fatal("each device must keep its copy", err)
	}
	want := pathBlob(100, 200, intPtr(0), []uint64{1}, false)
	if !bytes.Equal(rows[0].Blob, want) {
		t.Fatal("a block that went back to an old version did not win")
	}
	if current := currentView(rows); len(current) != 1 || current[0].DatabaseID != 2 {
		t.Fatal("a restored copy must be one entry")
	}
}
