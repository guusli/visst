package webauthn

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"
)

// errOutsideSubset is CBOR that Go does not decode, because the Ruby cbor
// gem might read it differently or fail on it: floats, tags, indefinite
// lengths, non-shortest lengths, integers outside int64, duplicate or
// composite map keys, invalid UTF-8 in text and deep nesting.
var errOutsideSubset = errors.New("cbor outside the subset Go decodes as Ruby does")

const maxCBORDepth = 16

type cborKind int

const (
	// cborAbsent is the zero item: what lookup gives for a missing key.
	cborAbsent cborKind = iota
	cborInt
	cborBytes
	cborText
	cborArray
	cborMap
	cborFalse
	cborTrue
	cborNull
)

// cborItem is a decoded CBOR data item of the subset. A map keeps its
// entries in their order; keys are unique.
type cborItem struct {
	kind   cborKind
	number int64
	data   []byte
	items  []cborItem
	keys   []cborItem
}

// truthy is Ruby truthiness of the decoded value: everything but nil and
// false.
func (c cborItem) truthy() bool {
	return c.kind != cborAbsent && c.kind != cborNull && c.kind != cborFalse
}

// lookup is Hash#[] on a decoded map for an integer or text key; the zero
// item and false when the key is not there.
func (c cborItem) lookup(key cborItem) (cborItem, bool) {
	want := key.identity()
	for i, k := range c.keys {
		if k.identity() == want {
			return c.items[i], true
		}
	}
	return cborItem{}, false
}

func (c cborItem) lookupInt(key int64) (cborItem, bool) {
	return c.lookup(cborItem{kind: cborInt, number: key})
}

func (c cborItem) lookupText(key string) (cborItem, bool) {
	return c.lookup(cborItem{kind: cborText, data: []byte(key)})
}

// identity is how Ruby's Hash tells keys apart, for the key kinds the
// subset allows. Byte and text strings with the same bytes collide on
// purpose: Ruby treats ASCII ones as the same key, so a map with both is
// refused as a duplicate.
func (c cborItem) identity() string {
	switch c.kind {
	case cborInt:
		return "i" + strconv.FormatInt(c.number, 10)
	case cborBytes, cborText:
		return "s" + string(c.data)
	}
	return ""
}

// decodeCBORItem decodes the first data item of data and returns how many
// bytes it took. Within the subset that is also the length of the item as
// the cbor gem encodes it again, which webauthn-ruby relies on to find the
// end of the credential public key.
func decodeCBORItem(data []byte) (cborItem, int, error) {
	d := cborDecoder{data: data}
	item, err := d.item(0)
	if err != nil {
		return cborItem{}, 0, err
	}
	return item, d.offset, nil
}

// decodeCBOR is CBOR.decode: exactly one data item.
func decodeCBOR(data []byte) (cborItem, error) {
	item, n, err := decodeCBORItem(data)
	if err != nil {
		return cborItem{}, err
	}
	if n != len(data) {
		return cborItem{}, fmt.Errorf("%w: extra bytes after the item", errOutsideSubset)
	}
	return item, nil
}

type cborDecoder struct {
	data   []byte
	offset int
}

func (d *cborDecoder) item(depth int) (cborItem, error) {
	if depth > maxCBORDepth {
		return cborItem{}, fmt.Errorf("%w: nested too deep", errOutsideSubset)
	}
	if d.offset >= len(d.data) {
		return cborItem{}, fmt.Errorf("%w: unexpected end", errOutsideSubset)
	}
	initial := d.data[d.offset]
	d.offset++
	major, info := initial>>5, initial&0x1f
	if major == 7 {
		return simpleItem(info)
	}
	if major == 6 {
		return cborItem{}, fmt.Errorf("%w: tag", errOutsideSubset)
	}
	argument, err := d.argument(info)
	if err != nil {
		return cborItem{}, err
	}
	switch major {
	case 0:
		return intItem(argument, false)
	case 1:
		return intItem(argument, true)
	case 2, 3:
		return d.stringItem(major, argument)
	case 4:
		return d.arrayItem(argument, depth)
	default:
		return d.mapItem(argument, depth)
	}
}

func simpleItem(info byte) (cborItem, error) {
	switch info {
	case 20:
		return cborItem{kind: cborFalse}, nil
	case 21:
		return cborItem{kind: cborTrue}, nil
	case 22:
		return cborItem{kind: cborNull}, nil
	}
	return cborItem{}, fmt.Errorf("%w: simple value or float %d", errOutsideSubset, info)
}

// argument reads the argument of the initial byte, refusing indefinite and
// longer than necessary encodings.
func (d *cborDecoder) argument(info byte) (uint64, error) {
	if info < 24 {
		return uint64(info), nil
	}
	size := map[byte]int{24: 1, 25: 2, 26: 4, 27: 8}[info]
	if size == 0 {
		return 0, fmt.Errorf("%w: indefinite or reserved length", errOutsideSubset)
	}
	if len(d.data)-d.offset < size {
		return 0, fmt.Errorf("%w: unexpected end", errOutsideSubset)
	}
	raw := d.data[d.offset : d.offset+size]
	d.offset += size
	var value, smallest uint64
	switch size {
	case 1:
		value, smallest = uint64(raw[0]), 24
	case 2:
		value, smallest = uint64(binary.BigEndian.Uint16(raw)), 1<<8
	case 4:
		value, smallest = uint64(binary.BigEndian.Uint32(raw)), 1<<16
	default:
		value, smallest = binary.BigEndian.Uint64(raw), 1<<32
	}
	if value < smallest {
		return 0, fmt.Errorf("%w: argument not in its shortest form", errOutsideSubset)
	}
	return value, nil
}

func intItem(argument uint64, negative bool) (cborItem, error) {
	if argument > math.MaxInt64 {
		return cborItem{}, fmt.Errorf("%w: integer outside int64", errOutsideSubset)
	}
	if negative {
		return cborItem{kind: cborInt, number: -1 - int64(argument)}, nil
	}
	return cborItem{kind: cborInt, number: int64(argument)}, nil
}

func (d *cborDecoder) stringItem(major byte, length uint64) (cborItem, error) {
	if length > uint64(len(d.data)-d.offset) {
		return cborItem{}, fmt.Errorf("%w: unexpected end", errOutsideSubset)
	}
	data := d.data[d.offset : d.offset+int(length)]
	d.offset += int(length)
	if major == 2 {
		return cborItem{kind: cborBytes, data: data}, nil
	}
	if !utf8.Valid(data) {
		return cborItem{}, fmt.Errorf("%w: text is not UTF-8", errOutsideSubset)
	}
	return cborItem{kind: cborText, data: data}, nil
}

func (d *cborDecoder) arrayItem(length uint64, depth int) (cborItem, error) {
	if length > uint64(len(d.data)-d.offset) {
		return cborItem{}, fmt.Errorf("%w: unexpected end", errOutsideSubset)
	}
	item := cborItem{kind: cborArray}
	for range length {
		element, err := d.item(depth + 1)
		if err != nil {
			return cborItem{}, err
		}
		item.items = append(item.items, element)
	}
	return item, nil
}

func (d *cborDecoder) mapItem(length uint64, depth int) (cborItem, error) {
	if length > uint64(len(d.data)-d.offset) {
		return cborItem{}, fmt.Errorf("%w: unexpected end", errOutsideSubset)
	}
	item := cborItem{kind: cborMap}
	seen := map[string]bool{}
	for range length {
		key, err := d.item(depth + 1)
		if err != nil {
			return cborItem{}, err
		}
		identity := key.identity()
		if identity == "" {
			return cborItem{}, fmt.Errorf("%w: map key that is not an integer or a string", errOutsideSubset)
		}
		if seen[identity] {
			return cborItem{}, fmt.Errorf("%w: duplicate map key", errOutsideSubset)
		}
		seen[identity] = true
		value, err := d.item(depth + 1)
		if err != nil {
			return cborItem{}, err
		}
		item.keys = append(item.keys, key)
		item.items = append(item.items, value)
	}
	return item, nil
}
