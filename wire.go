package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"encoding/binary"
	"fmt"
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

func parseWire(data []byte) (wireMessage, error) {
	out := wireMessage{}
	for pos := 0; pos < len(data); {
		tag, next, ok := readVarint(data, pos)
		if !ok || tag < 8 {
			return nil, fmt.Errorf("invalid protobuf tag")
		}
		pos = next
		number := int(tag >> 3)
		wire := int(tag & 7)
		var value any
		switch wire {
		case 0:
			var n uint64
			n, pos, ok = readVarint(data, pos)
			if !ok {
				return nil, fmt.Errorf("cut protobuf varint")
			}
			value = n
		case 1:
			if len(data)-pos < 8 {
				return nil, fmt.Errorf("cut protobuf fixed64")
			}
			value = append([]byte(nil), data[pos:pos+8]...)
			pos += 8
		case 2:
			var length uint64
			length, pos, ok = readVarint(data, pos)
			if !ok || length > uint64(len(data)-pos) {
				return nil, fmt.Errorf("cut protobuf bytes")
			}
			value = append([]byte(nil), data[pos:pos+int(length)]...)
			pos += int(length)
		case 5:
			if len(data)-pos < 4 {
				return nil, fmt.Errorf("cut protobuf fixed32")
			}
			value = append([]byte(nil), data[pos:pos+4]...)
			pos += 4
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type")
		}
		out[number] = append(out[number], wireField{wire: wire, value: value})
	}
	return out, nil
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
