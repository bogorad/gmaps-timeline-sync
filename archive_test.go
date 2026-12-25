package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveIsIdempotentAndKeepsChangedVersions(t *testing.T) {
	stateDir := t.TempDir()
	firstRows := []segmentRow{testRow(1, "SyntheticPhone", "archive-segment", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{0}, false))}
	secondRows := []segmentRow{testRow(1, "SyntheticPhone", "archive-segment", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{10}, false))}
	firstData := snapshotBytes(1, "SyntheticPhone", firstRows)
	secondData := snapshotBytes(1, "SyntheticPhone", secondRows)
	if err := writeArchive(stateDir, []archiveObject{testObject("1;semantic_segment_table;1;1024", 1, firstData)}, time.Unix(1000, 0)); err != nil {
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
	if err != nil || string(decoded) != string(testObject("1;semantic_segment_table;1;1024", 1, firstData).Data) {
		t.Fatal("archive object did not preserve the complete snapshot")
	}

	if err := writeArchive(stateDir, []archiveObject{testObject("1;semantic_segment_table;1;1024", 1, firstData)}, time.Unix(2000, 0)); err != nil {
		t.Fatal(err)
	}
	secondIndex := readIndex()
	if len(secondIndex.Entries) != 1 || secondIndex.Entries[0].FirstSeen != firstIndex.Entries[0].FirstSeen || !secondIndex.Entries[0].LastSeen.Equal(time.Unix(2000, 0)) {
		t.Fatal("repeating an archive object changed its identity or sequence")
	}

	if err := writeArchive(stateDir, []archiveObject{testObject("1;semantic_segment_table;1;1024", 1, secondData)}, time.Unix(3000, 0)); err != nil {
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
	all := []byte{}
	for _, object := range result.Archive {
		all = append(all, object.Data...)
	}
	if !bytes.Contains(all, fieldBytes(3, badSnapshot)) || !bytes.Contains(all, unknownInner) {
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
	object := func(database uint64, offset uint64) archiveObject {
		rows := []segmentRow{testRow(database, "SyntheticPhone", "one", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{offset}, false))}
		return testObject(fmt.Sprintf("%d;semantic_segment_table;1;1024", database), database, snapshotBytes(database, "SyntheticPhone", rows))
	}
	for step, objects := range [][]archiveObject{{object(1, 1)}, {object(1, 2)}, {object(1, 1), object(2, 3)}} {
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

// withUnknown adds a field that this program does not know.
func withUnknown(message []byte, text string) []byte {
	return append(append([]byte(nil), message...), fieldString(900, text)...)
}

func TestArchiveKeepsTheCompleteElementAndTheAnswer(t *testing.T) {
	key := newTestKey(5)
	snapshot := withUnknown(snapshotBytes(1, "SyntheticPhone", []segmentRow{testRow(1, "SyntheticPhone", "one", 1, 2, 3, pathBlob(1, 2, intPtr(0), []uint64{0}, false))}), "in snapshot")
	sync := withUnknown(fieldBytes(3, snapshot), "in sync")
	plain := withUnknown(append(fieldString(1, "type.googleapis.com/google.internal.ExternalDbSync"), fieldBytes(2, sync)...), "in inner")
	// GellerE2eeElement: the data, syncType, and gmsVersion.
	e2ee := append(fieldBytes(1, encryptTestData(plain, key)), fieldVarint(2, 7)...)
	e2ee = append(e2ee, fieldString(3, "gms version")...)
	payload := withUnknown(append(fieldString(1, "type.googleapis.com/google.internal.GellerE2eeElement"), fieldBytes(2, e2ee)...), "in payload")
	element := withUnknown(append(fieldString(2, "1;semantic_segment_table;1;1024"), fieldBytes(3, payload)...), "in element")
	bare := withUnknown(fieldString(2, "1;semantic_segment_table;1025;2048"), "element without payload")
	syncResultMessage := append(fieldString(8, "token of the sync"), fieldBytes(5, element)...)
	syncResultMessage = append(syncResultMessage, fieldBytes(6, bare)...)
	item := withUnknown(fieldBytes(2, withUnknown(syncResultMessage, "in result")), "in item")
	answer := withUnknown(fieldBytes(1, item), "in answer")

	frame := grpcFrame(t, answer, false)
	runHealthyServers(t)
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame)
	})
	root := t.TempDir()
	credentialsPath := writeCredentialsFile(t, root, credentialsForTest(key, "synthetic-email", "synthetic-android", "synthetic-master"))
	stateDir := filepath.Join(root, "state")
	entries := 0
	for range 2 {
		commandOutput(t, "sync", "-credentials", credentialsPath, "-state-dir", stateDir, "-stale-after", "1000000h")
		index, err := readArchiveIndex(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		if entries != 0 && len(index.Entries) != entries {
			t.Fatal("a second run with the same data added an object")
		}
		entries = len(index.Entries)
	}
	index, _ := readArchiveIndex(stateDir)
	all := []byte{}
	for _, entry := range index.Entries {
		data, err := readArchiveObject(stateDir, entry.Hash)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, data...)
	}
	for _, text := range []string{"in snapshot", "in sync", "in inner", "gms version", "in payload", "in element", "element without payload", "token of the sync", "in result", "in item", "in answer"} {
		if !bytes.Contains(all, []byte(text)) {
			t.Errorf("lost: %s", text)
		}
	}
	if !bytes.Contains(all, fieldVarint(2, 7)) {
		t.Error("lost: syncType")
	}
	if rows, err := readArchive(stateDir); err != nil || len(rows) != 1 {
		t.Fatal("the archive view does not unwrap the element", err)
	}
}

// replacedObject is the element of one block with these rows.
func replacedObject(database uint64, snapshotSeconds int64, rows ...segmentRow) archiveObject {
	data := snapshotBytes(database, "SyntheticPhone", rows)
	data = append(data, fieldBytes(8, timestampBytes(snapshotSeconds, 0))...)
	// The last row id of the element changes with its content.
	return testObject(fmt.Sprintf("%d;semantic_segment_table;1;%d", database, len(rows)), database, data)
}

func entry(database uint64, kind int, id string, start, end int64) segmentRow {
	var blob []byte
	switch kind {
	case 1:
		blob = visitBlob(start, end, intPtr(0), true)
	case 2:
		blob = activityBlob(start, end, intPtr(0))
	default:
		blob = pathBlob(start, end, intPtr(0), []uint64{0}, false)
	}
	return testRow(database, "SyntheticPhone", id, start, end, kind, blob)
}

func superseded(t *testing.T, stateDir string) map[string]bool {
	t.Helper()
	rows, err := readArchive(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]bool{}
	for _, row := range currentView(rows) {
		result[row.SegmentID] = row.Superseded
	}
	return result
}

func TestReplacedEntriesAreSuperseded(t *testing.T) {
	const visit, movement, path = 1, 2, 3
	for name, test := range map[string]struct {
		old, now []segmentRow
		want     map[string]bool
	}{
		"replaced by a longer one": {
			[]segmentRow{entry(1, visit, "draft", 1000, 2000)}, []segmentRow{entry(1, visit, "final", 1000, 2500)},
			map[string]bool{"draft": true, "final": false}},
		"a drive became a part of a visit": {
			[]segmentRow{entry(1, movement, "drive", 1000, 2000)}, []segmentRow{entry(1, visit, "stay", 500, 3000)},
			map[string]bool{"drive": true, "stay": false}},
		"replaced by several together": {
			[]segmentRow{entry(1, visit, "draft", 1000, 2000)},
			[]segmentRow{entry(1, visit, "a", 1000, 1300), entry(1, movement, "b", 1300, 1500)},
			map[string]bool{"draft": true, "a": false, "b": false}},
		"less than half is covered": {
			[]segmentRow{entry(1, visit, "kept", 1000, 2000)}, []segmentRow{entry(1, visit, "next", 1501, 3000)},
			map[string]bool{"kept": false, "next": false}},
		"half is covered": {
			[]segmentRow{entry(1, visit, "gone", 1000, 2000)}, []segmentRow{entry(1, visit, "next", 1500, 3000)},
			map[string]bool{"gone": true, "next": false}},
		"touching": {
			[]segmentRow{entry(1, visit, "kept", 1000, 2000)}, []segmentRow{entry(1, visit, "next", 2000, 3000)},
			map[string]bool{"kept": false, "next": false}},
		"a path does not replace a visit": {
			[]segmentRow{entry(1, visit, "kept", 1000, 2000)}, []segmentRow{entry(1, path, "path", 1000, 2000)},
			map[string]bool{"kept": false, "path": false}},
		"a sub-visit that Google still sends": {
			[]segmentRow{entry(1, visit, "inner", 1200, 1400)},
			[]segmentRow{entry(1, visit, "outer", 1000, 2000), entry(1, visit, "inner", 1200, 1400)},
			map[string]bool{"inner": false, "outer": false}},
	} {
		t.Run(name, func(t *testing.T) {
			stateDir := t.TempDir()
			for step, rows := range [][]segmentRow{test.old, test.now} {
				if err := writeArchive(stateDir, []archiveObject{replacedObject(1, int64(100+step), rows...)}, time.Unix(int64(100+step), 0)); err != nil {
					t.Fatal(err)
				}
			}
			if got := superseded(t, stateDir); !maps.Equal(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestNewestSnapshotDecidesWhetherACopyWasReplaced(t *testing.T) {
	// Both phones have "draft". One of them replaced it.
	for _, test := range []struct {
		replacing, restored int64 // times of the last snapshot of each phone
		want                bool
	}{{300, 200, true}, {200, 300, false}} {
		stateDir := t.TempDir()
		steps := [][]archiveObject{
			{replacedObject(1, 100, entry(1, 1, "draft", 1000, 2000))},
			{replacedObject(1, test.replacing, entry(1, 1, "final", 1000, 2500)),
				replacedObject(2, test.restored, entry(2, 1, "draft", 1000, 2000))},
		}
		for step, objects := range steps {
			if err := writeArchive(stateDir, objects, time.Unix(int64(100+step), 0)); err != nil {
				t.Fatal(err)
			}
		}
		if got := superseded(t, stateDir)["draft"]; got != test.want {
			t.Errorf("replacing phone at %d, other at %d: superseded=%v", test.replacing, test.restored, got)
		}
	}
}

func TestExportMarksDeletedAndReplacedEntries(t *testing.T) {
	stateDir := t.TempDir()
	deleted := testRow(1, "SyntheticPhone", "deleted", 5000, 6000, 3, pathBlob(5000, 6000, intPtr(0), []uint64{0}, true))
	for step, rows := range [][]segmentRow{{entry(1, 1, "draft", 1000, 2000), deleted}, {entry(1, 1, "final", 1000, 2500), deleted}} {
		if err := writeArchive(stateDir, []archiveObject{replacedObject(1, int64(100+step), rows...)}, time.Unix(int64(100+step), 0)); err != nil {
			t.Fatal(err)
		}
	}
	export := func(args ...string) (total, replaced, removed int) {
		var document struct {
			SemanticSegments []map[string]any `json:"semanticSegments"`
		}
		if err := json.Unmarshal(commandOutput(t, append([]string{"export", "-state-dir", stateDir}, args...)...), &document); err != nil {
			t.Fatal(err)
		}
		for _, segment := range document.SemanticSegments {
			if segment["superseded"] == true {
				replaced++
			}
			if segment["deleted"] == true {
				removed++
			}
		}
		return len(document.SemanticSegments), replaced, removed
	}
	if total, replaced, removed := export(); total != 1 || replaced+removed != 0 {
		t.Fatal(total, replaced, removed)
	}
	if total, replaced, removed := export("-include-deleted"); total != 3 || replaced != 1 || removed != 1 {
		t.Fatal(total, replaced, removed)
	}
	var help bytes.Buffer
	run([]string{"export", "-h"}, &help, &help)
	if !strings.Contains(help.String(), `"deleted": true`) || !strings.Contains(help.String(), `"superseded": true`) {
		t.Fatal(help.String())
	}
}

func TestNewestSnapshotOfAnEntryWins(t *testing.T) {
	// Two devices have the entry; the newer snapshot says that it is deleted.
	object := func(database uint64, snapshotTime uint64, deleted bool) archiveObject {
		rows := []segmentRow{testRow(database, "SyntheticPhone", "one", 100, 200, 3, pathBlob(100, 200, intPtr(0), []uint64{0}, deleted))}
		data := append(snapshotBytes(database, "SyntheticPhone", rows), fieldBytes(8, timestampBytes(int64(snapshotTime), 0))...)
		return testObject(fmt.Sprint(database), database, data)
	}
	for _, order := range [][]uint64{{1, 2}, {2, 1}} {
		stateDir := t.TempDir()
		for step, database := range order {
			// Device 1 has the newer snapshot, whatever arrives last.
			if err := writeArchive(stateDir, []archiveObject{object(database, uint64(9000-database), database == 1)}, time.Unix(int64(100+step), 0)); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := readArchive(stateDir)
		if err != nil {
			t.Fatal(err)
		}
		current := currentView(rows)
		if len(current) != 1 || current[0].DatabaseID != 1 || !rowIsDeleted(current[0]) {
			t.Fatalf("order %v: the newest snapshot did not win", order)
		}
		now := time.Unix(100, 0).Add(30 * 24 * time.Hour)
		result, err := prepareSegments(rows, rows, stateFile{}, time.Time{}, now, nil)
		if err != nil || len(result.Output) != 0 {
			t.Fatal("a deleted entry went out as new data", err, len(result.Output))
		}
	}
}
