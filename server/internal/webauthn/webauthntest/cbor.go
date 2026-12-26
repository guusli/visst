package webauthntest

import (
	"encoding/binary"
	"fmt"
	"slices"
)

// Map is a CBOR map with its entries in order.
type Map []Pair

// Pair is a key and its value.
type Pair [2]any

// Encode writes v as canonical CBOR: int64 and int as integers, []byte as
// a byte string, string as text, bool, nil, []any as an array and Map or
// map[string]any (keys sorted) as a map.
func Encode(v any) ([]byte, error) {
	return appendItem(nil, v)
}

func appendItem(out []byte, v any) ([]byte, error) {
	switch value := v.(type) {
	case nil:
		return append(out, 0xf6), nil
	case bool:
		if value {
			return append(out, 0xf5), nil
		}
		return append(out, 0xf4), nil
	case int:
		return appendInt(out, int64(value)), nil
	case int64:
		return appendInt(out, value), nil
	case []byte:
		return append(appendHead(out, 2, uint64(len(value))), value...), nil
	case string:
		return append(appendHead(out, 3, uint64(len(value))), value...), nil
	case []any:
		out = appendHead(out, 4, uint64(len(value)))
		for _, element := range value {
			var err error
			if out, err = appendItem(out, element); err != nil {
				return nil, err
			}
		}
		return out, nil
	case map[string]any:
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		ordered := Map{}
		for _, key := range keys {
			ordered = append(ordered, Pair{key, value[key]})
		}
		return appendItem(out, ordered)
	case Map:
		out = appendHead(out, 5, uint64(len(value)))
		for _, pair := range value {
			var err error
			if out, err = appendItem(out, pair[0]); err != nil {
				return nil, err
			}
			if out, err = appendItem(out, pair[1]); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("cbor: cannot encode %T", v)
}

func appendInt(out []byte, value int64) []byte {
	if value < 0 {
		return appendHead(out, 1, uint64(-1-value))
	}
	return appendHead(out, 0, uint64(value))
}

func appendHead(out []byte, major byte, argument uint64) []byte {
	initial := major << 5
	switch {
	case argument < 24:
		return append(out, initial|byte(argument))
	case argument <= 0xff:
		return append(out, initial|24, byte(argument))
	case argument <= 0xffff:
		return binary.BigEndian.AppendUint16(append(out, initial|25), uint16(argument))
	case argument <= 0xffffffff:
		return binary.BigEndian.AppendUint32(append(out, initial|26), uint32(argument))
	}
	return binary.BigEndian.AppendUint64(append(out, initial|27), argument)
}
