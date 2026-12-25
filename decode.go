package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

type decodedSegment struct {
	ID         string
	DatabaseID uint64
	Model      string
	Start      time.Time
	End        time.Time
	StartOff   *int
	EndOff     *int
	Deleted    bool
	Superseded bool
	Trip       bool
	Output     map[string]any
	PathTimes  []time.Time
}

// decodeAll decodes each known entry, also deleted ones and trips. It returns
// the number of entries that it could not decode.
func decodeAll(rows []segmentRow) ([]decodedSegment, int) {
	segments := make([]decodedSegment, 0, len(rows))
	failed := 0
	for _, row := range rows {
		segment, err := decodeSegment(row)
		if err != nil {
			failed++
		} else if segment.Output != nil {
			segments = append(segments, segment)
		}
	}
	assignOffsets(segments)
	return segments, failed
}

// selectSegments drops deleted and replaced entries and trips unless they are
// wanted.
func selectSegments(segments []decodedSegment, deleted, trips bool) []decodedSegment {
	selected := make([]decodedSegment, 0, len(segments))
	for _, segment := range segments {
		if (deleted || (!segment.Deleted && !segment.Superseded)) && (trips || !segment.Trip) {
			selected = append(selected, segment)
		}
	}
	return selected
}

// decodeRows gives the entries of the files with new data.
func decodeRows(rows []segmentRow) ([]decodedSegment, int, error) {
	segments, failed := decodeAll(rows)
	if failed*100 > len(rows) {
		return nil, failed, fmt.Errorf("more than 1 percent of segments could not be decoded")
	}
	return selectSegments(segments, false, false), failed, nil
}

func decodeSegment(row segmentRow) (decodedSegment, error) {
	message, err := parseWire(row.Blob)
	if err != nil {
		return decodedSegment{}, fmt.Errorf("invalid segment")
	}
	deleted, _ := uintField(message, 4)
	startUnix, startNanos, ok := timestampField(message, 1)
	if !ok {
		startUnix = row.Start
		startNanos = 0
	}
	endUnix, endNanos, ok := timestampField(message, 2)
	if !ok {
		endUnix = row.End
		endNanos = 0
	}
	startOff, err := timezoneOffsetField(message, 7)
	if err != nil {
		return decodedSegment{}, err
	}
	endOff, err := timezoneOffsetField(message, 8)
	if err != nil {
		return decodedSegment{}, err
	}
	startOffset := 0
	if startOff != nil {
		startOffset = *startOff
	}
	endOffset := startOffset
	if endOff != nil {
		endOffset = *endOff
	}
	segment := decodedSegment{
		ID:         row.SegmentID,
		DatabaseID: row.DatabaseID,
		Model:      row.Model,
		Deleted:    deleted != 0,
		Superseded: row.Superseded,
		StartOff:   startOff,
		EndOff:     endOff,
		Start:      sourceTime(startUnix, int(startNanos), startOffset),
		End:        sourceTime(endUnix, int(endNanos), endOffset),
	}
	segment.Output = map[string]any{
		"startTime":                         formatSourceTime(segment.Start),
		"endTime":                           formatSourceTime(segment.End),
		"startTimeTimezoneUtcOffsetMinutes": startOffset,
		"endTimeTimezoneUtcOffsetMinutes":   endOffset,
	}
	if row.HierarchyLevel >= 0 {
		segment.Output["hierarchyLevel"] = row.HierarchyLevel
	}
	for _, item := range []struct {
		number int
		name   string
	}{
		{9, "finalizationStatus"},
		{10, "displayMode"},
		{11, "source"},
	} {
		if value, ok := uintField(message, item.number); ok {
			segment.Output[item.name] = value
		}
	}
	if segment.Deleted {
		segment.Output["deleted"] = true
	}
	if row.Superseded {
		segment.Output["superseded"] = true
	}
	switch row.Type {
	case 1:
		segment.Output["visit"] = decodeVisit(message)
	case 2:
		segment.Output["activity"] = decodeActivity(message)
	case 3:
		path, times := decodePath(message, startUnix, int(startNanos))
		segment.Output["timelinePath"] = path
		segment.PathTimes = times
	case 4:
		segment.Trip = true
		segment.Output["trip"] = map[string]any{"name": row.SegmentID}
	default:
		return decodedSegment{}, nil
	}
	return segment, nil
}

func timestampField(message wireMessage, number int) (int64, int32, bool) {
	nested, ok, err := nestedField(message, number)
	if !ok || err != nil {
		return 0, 0, false
	}
	seconds, ok := uintField(nested, 1)
	if !ok {
		return 0, 0, false
	}
	nanos, _ := uintField(nested, 2)
	if nanos >= 1_000_000_000 {
		return 0, 0, false
	}
	return int64(seconds), int32(nanos), true
}

func timezoneOffsetField(message wireMessage, number int) (*int, error) {
	value, ok := uintField(message, number)
	if !ok {
		return nil, nil
	}
	offset := int64(value)
	if offset <= -1440 || offset >= 1440 {
		return nil, fmt.Errorf("invalid timezone offset")
	}
	converted := int(offset)
	return &converted, nil
}

func sourceTime(seconds int64, nanos int, offsetMinutes int) time.Time {
	return time.Unix(seconds, int64(nanos)).In(time.FixedZone("", offsetMinutes*60))
}

func formatSourceTime(value time.Time) string {
	layout := "2006-01-02T15:04:05-07:00"
	if value.Nanosecond() != 0 {
		layout = "2006-01-02T15:04:05.000-07:00"
	}
	return value.Format(layout)
}

// assignOffsets gives an entry without a UTC offset the offset of the nearest
// earlier entry of the same device, else of the nearest later one.
func assignOffsets(segments []decodedSegment) {
	originalOffsets := make([]*int, len(segments))
	byDatabase := map[uint64][]int{}
	for index := range segments {
		originalOffsets[index] = segments[index].StartOff
		byDatabase[segments[index].DatabaseID] = append(byDatabase[segments[index].DatabaseID], index)
	}
	for _, indexes := range byDatabase {
		sort.SliceStable(indexes, func(i, j int) bool { return segments[indexes[i]].Start.Before(segments[indexes[j]].Start) })
		offsets := nearestOffsets(originalOffsets, indexes)
		for position, index := range indexes {
			segment := &segments[index]
			if segment.StartOff != nil {
				continue
			}
			offset := offsets[position]
			segment.StartOff = &offset
			segment.Start = sourceTime(segment.Start.Unix(), segment.Start.Nanosecond(), offset)
			segment.Output["startTime"] = formatSourceTime(segment.Start)
			segment.Output["startTimeTimezoneUtcOffsetMinutes"] = offset
			if segment.EndOff == nil {
				segment.EndOff = segment.StartOff
				segment.End = sourceTime(segment.End.Unix(), segment.End.Nanosecond(), offset)
				segment.Output["endTime"] = formatSourceTime(segment.End)
				segment.Output["endTimeTimezoneUtcOffsetMinutes"] = offset
			}
		}
	}
}

// nearestOffsets gives for each position the offset of the nearest earlier
// entry that has one, else of the nearest later one, else 0.
func nearestOffsets(offsets []*int, indexes []int) []int {
	result := make([]int, len(indexes))
	var later *int
	for position := len(indexes) - 1; position >= 0; position-- {
		if offset := offsets[indexes[position]]; offset != nil {
			later = offset
		}
		if later != nil {
			result[position] = *later
		}
	}
	var earlier *int
	for position, index := range indexes {
		if earlier != nil {
			result[position] = *earlier
		}
		if offsets[index] != nil {
			earlier = offsets[index]
		}
	}
	return result
}

func decodeVisit(message wireMessage) map[string]any {
	result := map[string]any{}
	data, ok, _ := nestedField(message, 3)
	if !ok {
		return result
	}
	candidateData, ok, _ := nestedField(data, 1)
	if !ok {
		return result
	}
	setProbability(result, candidateData, 2)
	if confirmed, ok := uintField(candidateData, 6); ok && confirmed != 0 {
		result["isConfirmed"] = true
	}
	top, ok, _ := nestedField(candidateData, 4)
	if !ok {
		return result
	}
	topResult := map[string]any{}
	if location, ok, _ := nestedField(top, 5); ok {
		if value, ok := pointString(location); ok {
			topResult["placeLocation"] = map[string]any{"latLng": value}
		}
	}
	if semantic, ok := uintField(top, 2); ok {
		topResult["semanticTypeCode"] = semantic
		topResult["semanticType"] = semanticType(semantic)
	}
	if placeType, ok := uintField(top, 1000); ok && placeType != 0 {
		topResult["placeTypeCode"] = placeType
	}
	setProbability(topResult, top, 3)
	if feature, ok, _ := nestedField(top, 1); ok {
		fingerprint, fingerprintOK := fixed64Field(feature, 1)
		cell, cellOK := fixed64Field(feature, 2)
		if fingerprintOK && cellOK {
			id := placeID(cell, fingerprint)
			topResult["placeId"] = id
			topResult["placeUrl"] = "https://www.google.com/maps/place/?q=place_id:" + id
			topResult["featureId"] = fmt.Sprintf("0x%016x:0x%016x", cell, fingerprint)
		}
	}
	if len(topResult) > 0 {
		result["topCandidate"] = topResult
	}
	return result
}

func placeID(cell, fingerprint uint64) string {
	feature := make([]byte, 18)
	feature[0] = 0x09
	binary.LittleEndian.PutUint64(feature[1:9], cell)
	feature[9] = 0x11
	binary.LittleEndian.PutUint64(feature[10:18], fingerprint)
	value := append([]byte{0x0a, 0x12}, feature...)
	return base64.RawURLEncoding.EncodeToString(value)
}

func decodeActivity(message wireMessage) map[string]any {
	result := map[string]any{}
	data, ok, _ := nestedField(message, 3)
	if !ok {
		return result
	}
	activity, ok, _ := nestedField(data, 2)
	if !ok {
		return result
	}
	if start, ok, _ := nestedField(activity, 1); ok {
		if value, ok := pointString(start); ok {
			result["start"] = map[string]any{"latLng": value}
		}
	}
	if end, ok, _ := nestedField(activity, 2); ok {
		if value, ok := pointString(end); ok {
			result["end"] = map[string]any{"latLng": value}
		}
	}
	if distance, ok := fixed32Field(activity, 3); ok {
		value := float64(math.Float32frombits(distance))
		if !math.IsNaN(value) && value >= 0 && value < 1e8 {
			result["distanceMeters"] = round(value, 2)
		}
	}
	if top, ok, _ := nestedField(activity, 6); ok {
		candidate := map[string]any{}
		if kind, ok := uintField(top, 1); ok {
			candidate["typeCode"] = kind
			candidate["type"] = activityType(kind)
			setProbability(candidate, top, 2)
		}
		if len(candidate) > 0 {
			result["topCandidate"] = candidate
		}
	}
	return result
}

func decodePath(message wireMessage, startUnix int64, startNanos int) ([]map[string]any, []time.Time) {
	path := make([]map[string]any, 0)
	times := make([]time.Time, 0)
	data, ok, _ := nestedField(message, 3)
	if !ok {
		return path, times
	}
	inner, ok, _ := nestedField(data, 3)
	if !ok {
		return path, times
	}
	lats := packedFixed32(inner, 4)
	lngs := packedFixed32(inner, 5)
	offsets := packedVarints(inner, 6)
	count := len(lats)
	if len(lngs) < count {
		count = len(lngs)
	}
	path = make([]map[string]any, 0, count)
	times = make([]time.Time, 0, count)
	for index := 0; index < count; index++ {
		offset := uint64(0)
		hasOffset := index < len(offsets)
		if hasOffset {
			offset = offsets[index]
		}
		pointTime := time.Unix(startUnix, int64(startNanos)).UTC().Add(time.Duration(offset) * time.Minute)
		point := map[string]any{
			"point": coordinateString(lats[index], lngs[index]),
			"time":  pointTime.Format(time.RFC3339Nano),
		}
		if hasOffset {
			point["durationMinutesOffsetFromStartTime"] = strconv.FormatUint(offset, 10)
		}
		path = append(path, point)
		times = append(times, pointTime)
	}
	return path, times
}

func packedFixed32(message wireMessage, number int) []int32 {
	var result []int32
	for _, field := range message[number] {
		if field.wire != 2 {
			continue
		}
		value, ok := field.value.([]byte)
		if !ok {
			continue
		}
		for index := 0; index+4 <= len(value); index += 4 {
			result = append(result, int32(binary.LittleEndian.Uint32(value[index:index+4])))
		}
	}
	return result
}

func packedVarints(message wireMessage, number int) []uint64 {
	var result []uint64
	for _, field := range message[number] {
		if field.wire == 0 {
			if value, ok := field.value.(uint64); ok {
				result = append(result, value)
			}
			continue
		}
		value, ok := field.value.([]byte)
		if !ok || field.wire != 2 {
			continue
		}
		for pos := 0; pos < len(value); {
			varint, next, ok := readVarint(value, pos)
			if !ok {
				break
			}
			result = append(result, varint)
			pos = next
		}
	}
	return result
}

// setProbability leaves out a value that is not a number: JSON has none.
func setProbability(target map[string]any, message wireMessage, number int) {
	bits, ok := fixed32Field(message, number)
	value := float64(math.Float32frombits(bits))
	if ok && !math.IsNaN(value) && !math.IsInf(value, 0) {
		target["probability"] = round(value, 4)
	}
}

func pointString(message wireMessage) (string, bool) {
	lat, ok := fixed32Field(message, 1)
	if !ok {
		return "", false
	}
	lon, ok := fixed32Field(message, 2)
	if !ok {
		return "", false
	}
	return coordinateString(int32(lat), int32(lon)), true
}

func coordinateString(lat, lon int32) string {
	return fmt.Sprintf("%.7f°, %.7f°", float64(lat)/1e7, float64(lon)/1e7)
}

func semanticType(value uint64) string {
	switch value {
	case 0:
		return "UNKNOWN"
	case 1:
		return "HOME"
	case 2:
		return "WORK"
	case 4:
		return "INFERRED"
	case 5:
		return "SEARCHED_ADDRESS"
	default:
		return "CODE_" + strconv.FormatUint(value, 10)
	}
}

// activityNames names the type codes. odlh_export.py of timeline-export names
// some of them wrong, for example it calls bus and train rides car rides. 31 and
// 36 are probable, not certain.
var activityNames = map[uint64]string{
	0: "unknown", 2: "walking", 3: "cycling", 4: "in vehicle", 5: "flying", 6: "running",
	7: "in bus", 8: "in train", 9: "in subway", 10: "in tram", 11: "in ferry",
	29: "in passenger vehicle", 30: "motorcycling", 31: "sailing", 36: "in vehicle",
}

func activityType(value uint64) string {
	if name, ok := activityNames[value]; ok {
		return name
	}
	return "code_" + strconv.FormatUint(value, 10)
}
