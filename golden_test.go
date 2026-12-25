package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The files golden_* are the output of the Python programs of
// timeline-export for the synthetic data in golden_input.json.

func readTestData(t *testing.T, name string, target any) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("cannot read %s: %v", name, err)
	}
	if target != nil {
		if err := json.Unmarshal(data, target); err != nil {
			t.Fatalf("invalid %s: %v", name, err)
		}
	}
	return data
}

// goldenState archives the synthetic data as one download.
func goldenState(t *testing.T) string {
	t.Helper()
	var input struct {
		Rows []struct {
			ID         string `json:"id"`
			Type       int    `json:"type"`
			Start, End int64
			Blob       string
		}
		PlaceCache json.RawMessage `json:"placeCache"`
	}
	readTestData(t, "golden_input.json", &input)
	rows := make([]segmentRow, 0, len(input.Rows))
	for _, row := range input.Rows {
		blob, err := base64.StdEncoding.DecodeString(row.Blob)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, testRow(1, "SyntheticPhone", row.ID, row.Start, row.End, row.Type, blob))
	}
	stateDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, placeCacheFile), input.PlaceCache, 0600); err != nil {
		t.Fatal(err)
	}
	object := testObject("1;semantic_segment_table;1;1024", 1, snapshotBytes(1, "SyntheticPhone", rows))
	if err := writeArchive(stateDir, []archiveObject{object}, time.Unix(1_800_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	return stateDir
}

func commandOutput(t *testing.T, args ...string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if status := run(args, &stdout, &stderr); status != 0 {
		t.Fatalf("%v: status %d: %s", args, status, stderr.String())
	}
	return stdout.Bytes()
}

func decodeJSON(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

// withoutAdded removes the two fields that this program has and the reference
// does not have, and checks that they are there.
func withoutAdded(t *testing.T, document map[string]any) map[string]any {
	t.Helper()
	for _, raw := range document["semanticSegments"].([]any) {
		segment := raw.(map[string]any)
		points, _ := segment["timelinePath"].([]any)
		for _, rawPoint := range points {
			point := rawPoint.(map[string]any)
			if _, err := time.Parse(time.RFC3339Nano, point["time"].(string)); err != nil {
				t.Fatal("a path point has no absolute time")
			}
			delete(point, "time")
		}
		delete(segment, "hierarchyLevel")
		delete(segment, "deleted")
	}
	return document
}

// ourNames turns the activity names of the reference into ours. They differ on
// purpose, because the reference names some type codes wrong; in this data only
// code 11 is one of them, which the reference calls cycling.
var ourNames = strings.NewReplacer(`"cycling"`, `"in ferry"`, "by bike", "ferry")

func compareJSON(t *testing.T, golden string, actual map[string]any) {
	t.Helper()
	var expected map[string]any
	if err := json.Unmarshal([]byte(ourNames.Replace(string(readTestData(t, golden, nil)))), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, expected) {
		data, _ := json.MarshalIndent(actual, "", " ")
		t.Fatalf("output differs from %s:\n%s", golden, data)
	}
}

func TestGoldenExports(t *testing.T) {
	// The output must not depend on the time zone of the machine.
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	oldZone := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = oldZone })
	stateDir := goldenState(t)

	rows, err := readCurrent(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	// The segments before the full export adds its records to them.
	for golden, includeDeleted := range map[string]bool{"golden_segments.json": false, "golden_segments_deleted.json": true} {
		segments, _ := exportSegments(rows, includeDeleted)
		data, err := json.Marshal(map[string]any{"semanticSegments": segments})
		if err != nil {
			t.Fatal(err)
		}
		compareJSON(t, golden, withoutAdded(t, decodeJSON(t, data)))
	}
	compareJSON(t, "golden_full.json", withoutAdded(t, decodeJSON(t, commandOutput(t, "export", "-state-dir", stateDir))))
}

func TestGoldenAddressesAndComponents(t *testing.T) {
	var addresses []struct {
		Address string
		Parts   map[string]string
	}
	readTestData(t, "golden_address.json", &addresses)
	for _, item := range addresses {
		if actual := parseLocation(item.Address); !reflect.DeepEqual(actual, item.Parts) {
			t.Errorf("%q: got %v, want %v", item.Address, actual, item.Parts)
		}
	}
	var components []struct {
		Components []any
		Parts      map[string]any
	}
	readTestData(t, "golden_components.json", &components)
	for _, item := range components {
		record := placeRecord(map[string]any{"addressComponents": item.Components})
		for _, key := range []string{"town", "country", "countryCode", "adminArea", "postalCode"} {
			if !reflect.DeepEqual(record[key], item.Parts[key]) {
				t.Errorf("%s: got %v, want %v", key, record[key], item.Parts[key])
			}
		}
	}
}
