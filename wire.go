package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/binary"
	"fmt"
	"slices"
)

type wireField struct {
	wire  int
	value any
}

type wireMessage map[int][]wireField

func appendVarint(dst []byte, n uint64) []byte {
	for n >= 0x80 {
		dst = append(dst, byte(n)|0x80)
		n >>= 7
	}
	return append(dst, byte(n))
}

func fieldVarint(number int, value uint64) []byte {
	out := appendVarint(nil, uint64(number<<3))
	return appendVarint(out, value)
}

func fieldBytes(number int, value []byte) []byte {
	out := appendVarint(nil, uint64(number<<3|2))
	out = appendVarint(out, uint64(len(value)))
	return append(out, value...)
}

func fieldString(number int, value string) []byte { return fieldBytes(number, []byte(value)) }

// rawField is one field of a message with its bytes as they are.
type rawField struct {
	number, wire int
	whole        []byte // tag and value
	value        []byte // content of a fixed or length-delimited field
	varint       uint64
}

func rawFields(data []byte) ([]rawField, error) {
	var fields []rawField
	for pos := 0; pos < len(data); {
		start := pos
		tag, next, ok := readVarint(data, pos)
		if !ok || tag < 8 {
			return nil, fmt.Errorf("invalid protobuf tag")
		}
		pos = next
		field := rawField{number: int(tag >> 3), wire: int(tag & 7)}
		length := uint64(0)
		switch field.wire {
		case 0:
			field.varint, pos, ok = readVarint(data, pos)
			if !ok {
				return nil, fmt.Errorf("cut protobuf varint")
			}
		case 1:
			length = 8
		case 2:
			length, pos, ok = readVarint(data, pos)
			if !ok {
				return nil, fmt.Errorf("cut protobuf bytes")
			}
		case 5:
			length = 4
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type")
		}
		if length > uint64(len(data)-pos) {
			return nil, fmt.Errorf("cut protobuf field")
		}
		field.value = data[pos : pos+int(length)]
		pos += int(length)
		field.whole = data[start:pos]
		fields = append(fields, field)
	}
	return fields, nil
}

func parseWire(data []byte) (wireMessage, error) {
	fields, err := rawFields(data)
	if err != nil {
		return nil, err
	}
	out := wireMessage{}
	for _, field := range fields {
		var value any = field.varint
		if field.wire != 0 {
			value = field.value
		}
		out[field.number] = append(out[field.number], wireField{wire: field.wire, value: value})
	}
	return out, nil
}

// mapField returns the message with change applied to the content of each
// length-delimited field of this number. All other bytes stay as they are.
func mapField(data []byte, number int, change func([]byte) []byte) []byte {
	fields, err := rawFields(data)
	if err != nil {
		return data
	}
	out := []byte{}
	for _, field := range fields {
		if field.number == number && field.wire == 2 {
			out = append(out, fieldBytes(number, change(field.value))...)
		} else {
			out = append(out, field.whole...)
		}
	}
	return out
}

// dropFields returns the message without the fields of these numbers.
func dropFields(data []byte, numbers ...int) []byte {
	fields, err := rawFields(data)
	if err != nil {
		return data
	}
	out := []byte{}
	for _, field := range fields {
		if !slices.Contains(numbers, field.number) {
			out = append(out, field.whole...)
		}
	}
	return out
}

func replaceField(data []byte, number int, value []byte) []byte {
	return mapField(data, number, func([]byte) []byte { return value })
}

func readVarint(data []byte, pos int) (uint64, int, bool) {
	var result uint64
	for shift := uint(0); shift < 64 && pos < len(data); shift += 7 {
		b := data[pos]
		pos++
		result |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return result, pos, true
		}
	}
	return 0, pos, false
}

func firstField(message wireMessage, number int) (wireField, bool) {
	fields := message[number]
	if len(fields) == 0 {
		return wireField{}, false
	}
	return fields[0], true
}

func bytesField(message wireMessage, number int) ([]byte, bool) {
	field, ok := firstField(message, number)
	if !ok || field.wire != 2 {
		return nil, false
	}
	value, ok := field.value.([]byte)
	return value, ok
}

func stringField(message wireMessage, number int) (string, bool) {
	value, ok := bytesField(message, number)
	return string(value), ok
}

func uintField(message wireMessage, number int) (uint64, bool) {
	field, ok := firstField(message, number)
	if !ok || field.wire != 0 {
		return 0, false
	}
	value, ok := field.value.(uint64)
	return value, ok
}

func fixed32Field(message wireMessage, number int) (uint32, bool) {
	field, ok := firstField(message, number)
	if !ok || field.wire != 5 {
		return 0, false
	}
	value, ok := field.value.([]byte)
	if !ok || len(value) != 4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(value), true
}

func fixed64Field(message wireMessage, number int) (uint64, bool) {
	field, ok := firstField(message, number)
	if !ok || field.wire != 1 {
		return 0, false
	}
	value, ok := field.value.([]byte)
	if !ok || len(value) != 8 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(value), true
}

func nestedField(message wireMessage, number int) (wireMessage, bool, error) {
	value, ok := bytesField(message, number)
	if !ok {
		return nil, false, nil
	}
	parsed, err := parseWire(value)
	return parsed, true, err
}
