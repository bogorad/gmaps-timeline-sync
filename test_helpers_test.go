package main

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

var testMainDevices = []string{"MainPhone"}

func prepare(rows []segmentRow, state stateFile, start, now time.Time) (runResult, error) {
	return prepareSegments(rows, nil, state, start, now, 48*time.Hour, testMainDevices)
}

const (
	testFeatureCell        = uint64(0x0102030405060708)
	testFeatureFingerprint = uint64(0x1112131415161718)
	testPlaceID            = "ChIJCAcGBQQDAgERGBcWFRQTEhE"
	testCoordinate         = "12.3456789°, 23.4567890°"
)

var (
	testLat = int32(123456789)
	testLon = int32(234567890)
)

func intPtr(value int) *int { return &value }

func newTestKey(seed byte) []byte {
	key := make([]byte, 32)
	for index := range key {
		key[index] = seed + byte(index)
	}
	return key
}

func fieldFixed32(number int, value uint32) []byte {
	out := appendVarint(nil, uint64(number<<3|5))
	var raw [4]byte
	binary.LittleEndian.PutUint32(raw[:], value)
	return append(out, raw[:]...)
}

func fieldFixed64(number int, value uint64) []byte {
	out := appendVarint(nil, uint64(number<<3|1))
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], value)
	return append(out, raw[:]...)
}

func timestampBytes(seconds int64, nanos int32) []byte {
	out := fieldVarint(1, uint64(seconds))
	if nanos != 0 {
		out = append(out, fieldVarint(2, uint64(nanos))...)
	}
	return out
}

func pointBytes(lat, lon int32) []byte {
	out := fieldFixed32(1, uint32(lat))
	return append(out, fieldFixed32(2, uint32(lon))...)
}

func addOffset(segment []byte, offset *int) []byte {
	if offset != nil {
		segment = append(segment, fieldVarint(7, uint64(int64(*offset)))...)
	}
	return segment
}

func pathBlob(start, end int64, offset *int, pointOffsets []uint64, deleted bool) []byte {
	lats := make([]byte, 0, 4*len(pointOffsets))
	lons := make([]byte, 0, 4*len(pointOffsets))
	for index := range pointOffsets {
		var raw [4]byte
		binary.LittleEndian.PutUint32(raw[:], uint32(testLat+int32(index*1000)))
		lats = append(lats, raw[:]...)
		binary.LittleEndian.PutUint32(raw[:], uint32(testLon+int32(index*1000)))
		lons = append(lons, raw[:]...)
	}
	packedOffsets := make([]byte, 0)
	for _, value := range pointOffsets {
		packedOffsets = appendVarint(packedOffsets, value)
	}
	inner := fieldBytes(4, lats)
	inner = append(inner, fieldBytes(5, lons)...)
	inner = append(inner, fieldBytes(6, packedOffsets)...)
	data := fieldBytes(3, inner)
	out := fieldBytes(1, timestampBytes(start, 0))
	out = append(out, fieldBytes(2, timestampBytes(end, 0))...)
	out = append(out, fieldBytes(3, data)...)
	out = addOffset(out, offset)
	if deleted {
		out = append(out, fieldVarint(4, 1)...)
	}
	return out
}

func visitBlob(start, end int64, offset *int, withFeature bool) []byte {
	top := []byte{}
	if withFeature {
		feature := fieldFixed64(1, testFeatureFingerprint)
		feature = append(feature, fieldFixed64(2, testFeatureCell)...)
		top = append(top, fieldBytes(1, feature)...)
	}
	top = append(top, fieldVarint(2, 1)...)
	top = append(top, fieldFixed32(3, math.Float32bits(0.9))...)
	top = append(top, fieldBytes(5, pointBytes(testLat, testLon))...)
	top = append(top, fieldVarint(1000, 42)...)
	candidate := fieldFixed32(2, math.Float32bits(0.8))
	candidate = append(candidate, fieldVarint(6, 1)...)
	candidate = append(candidate, fieldBytes(4, top)...)
	visitData := fieldBytes(1, candidate)
	out := fieldBytes(1, timestampBytes(start, 0))
	out = append(out, fieldBytes(2, timestampBytes(end, 0))...)
	out = append(out, fieldBytes(3, visitData)...)
	return addOffset(out, offset)
}

func visitBlobWithoutPlace(start, end int64, offset *int) []byte {
	candidate := fieldFixed32(2, math.Float32bits(0.8))
	visitData := fieldBytes(1, candidate)
	out := fieldBytes(1, timestampBytes(start, 0))
	out = append(out, fieldBytes(2, timestampBytes(end, 0))...)
	out = append(out, fieldBytes(3, visitData)...)
	return addOffset(out, offset)
}

func activityBlob(start, end int64, offset *int) []byte {
	top := fieldVarint(1, 2)
	top = append(top, fieldFixed32(2, math.Float32bits(0.75))...)
	activity := fieldBytes(1, pointBytes(testLat, testLon))
	activity = append(activity, fieldBytes(2, pointBytes(testLat+1000, testLon+1000))...)
	activity = append(activity, fieldFixed32(3, math.Float32bits(123.456))...)
	activity = append(activity, fieldBytes(6, top)...)
	data := fieldBytes(2, activity)
	out := fieldBytes(1, timestampBytes(start, 0))
	out = append(out, fieldBytes(2, timestampBytes(end, 0))...)
	out = append(out, fieldBytes(3, data)...)
	return addOffset(out, offset)
}

func activityBlobWithoutEndpoints(start, end int64, offset *int) []byte {
	activity := fieldFixed32(3, math.Float32bits(123.456))
	data := fieldBytes(2, activity)
	out := fieldBytes(1, timestampBytes(start, 0))
	out = append(out, fieldBytes(2, timestampBytes(end, 0))...)
	out = append(out, fieldBytes(3, data)...)
	return addOffset(out, offset)
}

func testRow(databaseID uint64, model, segmentID string, start, end int64, segmentType int, blob []byte) segmentRow {
	return segmentRow{
		DatabaseID: databaseID,
		Model:      model,
		SegmentID:  segmentID,
		Blob:       blob,
		Start:      start,
		End:        end,
		Type:       segmentType,
	}
}

func snapshotBytes(databaseID uint64, model string, rows []segmentRow) []byte {
	columns := []string{
		"segment_id",
		"start_timestamp_seconds",
		"end_timestamp_seconds",
		"segment_type",
		"semantic_segment",
	}
	out := fieldString(1, "semantic_segment_table")
	for _, column := range columns {
		out = append(out, fieldString(4, column)...)
	}
	for _, row := range rows {
		values := [][]byte{
			fieldString(3, row.SegmentID),
			fieldVarint(1, uint64(row.Start)),
			fieldVarint(1, uint64(row.End)),
			fieldVarint(1, uint64(row.Type)),
			fieldBytes(4, row.Blob),
		}
		rowMessage := []byte{}
		for _, value := range values {
			rowMessage = append(rowMessage, fieldBytes(1, value)...)
		}
		out = append(out, fieldBytes(5, rowMessage)...)
	}
	out = append(out, fieldVarint(6, databaseID)...)
	out = append(out, fieldString(7, model)...)
	return out
}

func testElement(databaseID uint64, block int64, model string, rows []segmentRow, key []byte, encrypted bool) []byte {
	firstID := uint64(block)*1024 + 1
	lastID := firstID + 1023
	elementID := fmt.Sprintf("%d;semantic_segment_table;%d;%d", databaseID, firstID, lastID)
	snapshot := snapshotBytes(databaseID, model, rows)
	externalSync := fieldBytes(3, snapshot)
	inner := fieldString(1, "type.googleapis.com/google.internal.ExternalDbSync")
	inner = append(inner, fieldBytes(2, externalSync)...)
	payload := inner
	if encrypted {
		e2ee := fieldBytes(1, encryptTestData(inner, key))
		payload = fieldString(1, "type.googleapis.com/google.internal.GellerE2eeElement")
		payload = append(payload, fieldBytes(2, e2ee)...)
	}
	out := fieldString(2, elementID)
	return append(out, fieldBytes(3, payload)...)
}

func encryptTestData(plain, key []byte) []byte {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	iv := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	return append(append([]byte(nil), iv...), aead.Seal(nil, iv, plain, nil)...)
}

func batchResponse(pageToken []byte, elements ...[]byte) []byte {
	result := []byte{}
	if len(pageToken) > 0 {
		result = append(result, fieldBytes(4, pageToken)...)
	}
	for index, element := range elements {
		fieldNumber := 5
		if index%2 == 1 {
			fieldNumber = 6
		}
		result = append(result, fieldBytes(fieldNumber, element)...)
	}
	item := fieldBytes(2, result)
	return fieldBytes(1, item)
}

func itemErrorResponse(detail []byte) []byte {
	item := fieldBytes(1, detail)
	return fieldBytes(1, item)
}

func grpcFrame(t *testing.T, message []byte, compressed bool) []byte {
	t.Helper()
	payload := message
	flag := byte(0)
	if compressed {
		var buffer bytes.Buffer
		writer := gzip.NewWriter(&buffer)
		if _, err := writer.Write(message); err != nil {
			t.Fatal("cannot compress test frame")
		}
		if err := writer.Close(); err != nil {
			t.Fatal("cannot finish test compression")
		}
		payload = buffer.Bytes()
		flag = 1
	}
	out := make([]byte, 5, 5+len(payload))
	out[0] = flag
	binary.BigEndian.PutUint32(out[1:5], uint32(len(payload)))
	return append(out, payload...)
}

func decodeRequestPageToken(t *testing.T, request *http.Request) []byte {
	t.Helper()
	body, err := io.ReadAll(request.Body)
	if err != nil {
		t.Error("cannot read gRPC request")
		return nil
	}
	frames, err := grpcFrames(body, "identity")
	if err != nil || len(frames) != 1 {
		t.Error("request is not one gRPC frame")
		return nil
	}
	message, err := parseWire(frames[0])
	if err != nil {
		t.Error("request is not protobuf")
		return nil
	}
	itemBytes, ok := bytesField(message, 1)
	if !ok {
		t.Error("request has no item")
		return nil
	}
	item, err := parseWire(itemBytes)
	if err != nil {
		t.Error("request item is not protobuf")
		return nil
	}
	pageToken, _ := bytesField(item, 3)
	return pageToken
}

func startOAuthTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = false
	server.TLS = &tls.Config{NextProtos: []string{"http/1.1"}}
	server.StartTLS()
	t.Cleanup(server.Close)
	oldEndpoint := oauthEndpoint
	oldClient := oauthHTTPClient
	oauthEndpoint = server.URL
	oauthHTTPClient = func() *http.Client {
		return &http.Client{Transport: &http.Transport{
			ForceAttemptHTTP2: false,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}},
		}}
	}
	t.Cleanup(func() {
		oauthEndpoint = oldEndpoint
		oauthHTTPClient = oldClient
	})
	return server
}

func startSyncTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	oldEndpoint := syncEndpoint
	oldClient := syncHTTPClient
	syncEndpoint = server.URL
	syncHTTPClient = func() *http.Client {
		return &http.Client{Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		}}
	}
	t.Cleanup(func() {
		syncEndpoint = oldEndpoint
		syncHTTPClient = oldClient
	})
	return server
}

func setTestClock(t *testing.T, now time.Time) {
	t.Helper()
	old := currentTime
	currentTime = func() time.Time { return now }
	t.Cleanup(func() { currentTime = old })
}

func writeCredentialsFile(t *testing.T, dir string, value credentials) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal("cannot encode test credentials")
	}
	path := dir + "/credentials.json"
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal("cannot write test credentials")
	}
	return path
}

func credentialsForTest(key []byte, email, androidID, masterToken string) credentials {
	return credentials{
		Email:       email,
		AndroidID:   androidID,
		MasterToken: masterToken,
		Key:         base64.StdEncoding.EncodeToString(key),
	}
}

func runHealthyServers(t *testing.T, elements ...[]byte) {
	t.Helper()
	frame := grpcFrame(t, batchResponse(nil, elements...), false)
	startOAuthTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if !strings.EqualFold(request.Header.Get("User-Agent"), "GoogleAuth/1.4") {
			http.Error(writer, "bad agent", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(writer, "Auth=synthetic-auth-token\n")
	})
	startSyncTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.ProtoMajor != 2 {
			http.Error(writer, "bad protocol", http.StatusHTTPVersionNotSupported)
			return
		}
		writer.Header().Set("grpc-status", "0")
		_, _ = writer.Write(frame)
	})
}

func outputFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal("cannot list test output")
	}
	result := make([]string, 0, len(entries))
	for _, entry := range entries {
		result = append(result, entry.Name())
	}
	return result
}

// testObject is the archive object of an element with this snapshot.
func testObject(elementID string, database uint64, snapshot []byte) archiveObject {
	inner := fieldString(1, "type.googleapis.com/google.internal.ExternalDbSync")
	inner = append(inner, fieldBytes(2, fieldBytes(3, snapshot))...)
	element := append(fieldString(2, elementID), fieldBytes(3, inner)...)
	return archiveObject{ElementID: elementID, DatabaseID: database, Data: element}
}
