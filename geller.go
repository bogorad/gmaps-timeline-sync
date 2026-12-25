package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type snapshot struct {
	DatabaseID uint64
	Model      string
	Rows       []segmentRow
}

type segmentRow struct {
	DatabaseID     uint64
	Model          string
	SegmentID      string
	Blob           []byte
	Start          int64
	End            int64
	Type           int
	Block          int64
	HierarchyLevel int // -1 when Google sends none
	Version        int // age of the archive block, see readArchive
	Superseded     bool
	SnapshotTime   int64 // time of the snapshot of the device, field 8
	Columns        []column
}

// column is one value of a row, as Google sent it.
type column struct {
	Name  string
	Value any // int64, float64, bool, string, []byte, or nil
}

type syncResult struct {
	Snapshots []snapshot
	Blocks    map[uint64]map[int64]bool
	Archive   []archiveObject
	// Raw is the body of each answer as received.
	Raw [][]byte
	// Envelope is the answers without their elements.
	Envelope []byte
	Pages    int
	// Err is the first problem of a message. The download continues, so that
	// all data reaches the archive.
	Err error
}

// archiveObject is one message for the archive: an element as Google sent it,
// with the decrypted payload in place of the encrypted one, or the parts of the
// answers around the elements (Envelope).
type archiveObject struct {
	ElementID  string
	DatabaseID uint64
	Model      string
	Data       []byte
	Envelope   bool
}

// collectResponse reads one answer and returns the token of the next page.
func collectResponse(message wireMessage, key []byte, result *syncResult) []byte {
	var next []byte
	problem := func(err error) {
		if result.Err == nil {
			result.Err = err
		}
	}
	for _, itemField := range message[1] {
		itemBytes, _ := itemField.value.([]byte)
		item, err := parseWire(itemBytes)
		if itemField.wire != 2 || err != nil {
			problem(fmt.Errorf("invalid gRPC result item"))
			continue
		}
		if _, ok := firstField(item, 1); ok {
			problem(fmt.Errorf("server returned an item error"))
			continue
		}
		resultBytes, ok := bytesField(item, 2)
		if !ok {
			continue
		}
		sync, err := parseWire(resultBytes)
		if err != nil {
			problem(fmt.Errorf("invalid gRPC sync result"))
			continue
		}
		if candidate, ok := bytesField(sync, 4); ok && len(next) == 0 {
			next = candidate
		}
		for _, number := range []int{5, 6} {
			for _, elementField := range sync[number] {
				elementBytes, _ := elementField.value.([]byte)
				if err := collectElement(elementBytes, key, result); err != nil {
					problem(err)
				}
			}
		}
	}
	return next
}

var errKey = errors.New("wrong key or new key epoch: a new login is necessary")

func collectElement(elementBytes []byte, key []byte, result *syncResult) error {
	element, err := parseWire(elementBytes)
	if err != nil {
		result.Archive = append(result.Archive, archiveObject{Data: elementBytes})
		return fmt.Errorf("invalid gRPC element")
	}
	elementID, _ := stringField(element, 2)
	databaseID := databaseIDFromElementID(elementID)
	block := int64(-1)
	parts := strings.Split(elementID, ";")
	if len(parts) == 4 && parts[1] == "semantic_segment_table" && allDigits(parts[0]) {
		if firstID, err := strconv.ParseUint(parts[2], 10, 64); err == nil {
			block = int64(firstID / 1024)
			if result.Blocks[databaseID] == nil {
				result.Blocks[databaseID] = map[int64]bool{}
			}
			result.Blocks[databaseID][block] = true
		}
	}
	object := archiveObject{ElementID: elementID, DatabaseID: databaseID}
	object.Data, err = openElement(elementBytes, key)
	snapshots, snapshotErr := elementSnapshots(object.Data)
	if err == nil {
		err = snapshotErr
	}
	for _, data := range snapshots {
		parsed, parseErr := parseSnapshot(data, block)
		if parsed.DatabaseID == 0 {
			parsed.DatabaseID = databaseID
			for i := range parsed.Rows {
				parsed.Rows[i].DatabaseID = databaseID
			}
		}
		object.DatabaseID, object.Model = parsed.DatabaseID, parsed.Model
		result.Snapshots = append(result.Snapshots, parsed)
		if err == nil {
			err = parseErr
		}
	}
	result.Archive = append(result.Archive, object)
	return err
}

// The payload of an element (field 3) is a GellerAny{typeUrl=1, value=2}. The
// value of an encrypted one is a GellerE2eeElement, whose field 1 is the
// encrypted GellerAny.

// openElement puts the decrypted bytes in the place of the encrypted ones and
// changes nothing else. On a failure it returns the element as it came.
func openElement(element, key []byte) ([]byte, error) {
	message, err := parseWire(element)
	if err != nil {
		return element, fmt.Errorf("invalid gRPC element")
	}
	payload, ok := bytesField(message, 3)
	if !ok {
		return element, nil
	}
	typeURL, value, err := readAny(payload)
	if err != nil {
		return element, fmt.Errorf("invalid encrypted element")
	}
	if !strings.Contains(typeURL, "GellerE2eeElement") {
		return element, nil
	}
	encrypted, err := parseWire(value)
	if err != nil {
		return element, fmt.Errorf("invalid encrypted element")
	}
	blob, _ := bytesField(encrypted, 1)
	plain, err := decrypt(blob, key)
	if err != nil {
		return element, errKey
	}
	value = replaceField(value, 1, plain)
	return replaceField(element, 3, replaceField(payload, 2, value)), nil
}

func readAny(data []byte) (typeURL string, value []byte, err error) {
	message, err := parseWire(data)
	if err != nil {
		return "", nil, err
	}
	typeURL, _ = stringField(message, 1)
	value, _ = bytesField(message, 2)
	return typeURL, value, nil
}

// elementSnapshots gives the database snapshots of an opened element. Other
// elements have none.
func elementSnapshots(element []byte) ([][]byte, error) {
	message, err := parseWire(element)
	if err != nil {
		return nil, fmt.Errorf("invalid gRPC element")
	}
	payload, ok := bytesField(message, 3)
	if !ok {
		return nil, nil
	}
	typeURL, value, err := readAny(payload)
	if err == nil && strings.Contains(typeURL, "GellerE2eeElement") {
		var encrypted wireMessage
		if encrypted, err = parseWire(value); err == nil {
			plain, _ := bytesField(encrypted, 1)
			typeURL, value, err = readAny(plain)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("invalid element payload")
	}
	if !strings.Contains(typeURL, "ExternalDbSync") {
		return nil, nil
	}
	sync, err := parseWire(value)
	if err != nil {
		return nil, fmt.Errorf("invalid external database data")
	}
	var snapshots [][]byte
	for _, field := range sync[3] {
		if data, ok := field.value.([]byte); ok {
			snapshots = append(snapshots, data)
		}
	}
	return snapshots, nil
}

// envelopeOf gives an answer without its elements: BatchSyncResponse{items=1},
// SyncResponseItem{syncResult=2}, SyncResult{mutations=5, results=6}.
func envelopeOf(answer []byte) []byte {
	return mapField(answer, 1, func(item []byte) []byte {
		return mapField(item, 2, func(result []byte) []byte { return dropFields(result, 5, 6) })
	})
}

func decrypt(blob, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(blob) < aead.NonceSize() {
		return nil, errors.New("short encrypted data")
	}
	return aead.Open(nil, blob[:aead.NonceSize()], blob[aead.NonceSize():], nil)
}

func databaseIDFromElementID(elementID string) uint64 {
	first, _, _ := strings.Cut(elementID, ";")
	value, _ := strconv.ParseUint(first, 10, 64)
	return value
}

func parseSnapshot(data []byte, block int64) (snapshot, error) {
	message, err := parseWire(data)
	if err != nil {
		return snapshot{}, fmt.Errorf("invalid external database snapshot")
	}
	table, _ := stringField(message, 1)
	databaseID, _ := uintField(message, 6)
	model, _ := stringField(message, 7)
	snapshotTime := timeValue(message, 8)
	result := snapshot{DatabaseID: databaseID, Model: model}
	if table != "semantic_segment_table" {
		return result, nil
	}
	columns := make([]string, 0, len(message[4]))
	for _, field := range message[4] {
		value, _ := field.value.([]byte)
		columns = append(columns, string(value))
	}
	for _, field := range message[5] {
		rowBytes, _ := field.value.([]byte)
		row, rowErr := parseRow(rowBytes, columns)
		if rowErr != nil {
			err = rowErr
			continue
		}
		row.DatabaseID, row.Model, row.Block = databaseID, model, block
		row.SnapshotTime = snapshotTime
		if row.SegmentID != "" && len(row.Blob) > 0 {
			result.Rows = append(result.Rows, row)
		}
	}
	return result, err
}

func parseRow(data []byte, columns []string) (segmentRow, error) {
	message, err := parseWire(data)
	if err != nil {
		return segmentRow{}, fmt.Errorf("invalid external database row")
	}
	row := segmentRow{HierarchyLevel: -1}
	for index, field := range message[1] {
		valueBytes, ok := field.value.([]byte)
		if index >= len(columns) || !ok {
			continue
		}
		value, err := parseColumnValue(valueBytes)
		if err != nil {
			return segmentRow{}, err
		}
		name := columns[index]
		row.Columns = append(row.Columns, column{name, value})
		number, isNumber := value.(int64)
		switch name {
		case "start_timestamp_seconds":
			row.Start = number
		case "end_timestamp_seconds":
			row.End = number
		case "segment_type":
			row.Type = int(number)
		case "hierarchy_level":
			if isNumber {
				row.HierarchyLevel = int(number)
			}
		case "segment_id":
			row.SegmentID, _ = value.(string)
		case "semantic_segment":
			row.Blob, _ = value.([]byte)
		}
	}
	return row, nil
}

func parseColumnValue(data []byte) (any, error) {
	message, err := parseWire(data)
	if err != nil {
		return nil, fmt.Errorf("invalid external database value")
	}
	if value, ok := uintField(message, 1); ok {
		return int64(value), nil
	}
	if bits, ok := fixed64Field(message, 2); ok {
		return math.Float64frombits(bits), nil
	}
	if value, ok := stringField(message, 3); ok {
		return value, nil
	}
	if value, ok := bytesField(message, 4); ok {
		return value, nil
	}
	if value, ok := uintField(message, 5); ok {
		return value != 0, nil
	}
	return nil, nil
}

func allDigits(value string) bool {
	_, err := strconv.ParseUint(value, 10, 64)
	return err == nil
}

// timeValue reads a time that is a number or a Timestamp message. Only times
// of the same form are compared.
func timeValue(message wireMessage, number int) int64 {
	if value, ok := uintField(message, number); ok {
		return int64(value)
	}
	if seconds, nanos, ok := timestampField(message, number); ok {
		return seconds*1_000_000_000 + int64(nanos)
	}
	return 0
}
