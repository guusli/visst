package categorize

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// member is one key of a JSON object, in the order Ruby's Hash keeps.
type member struct {
	key   string
	value any
}

// orderedObject is a JSON object as Ruby's JSON.parse gives it: keys in
// first-seen order, a repeated key's last value.
type orderedObject []member

func (o orderedObject) get(key string) (any, bool) {
	for _, m := range o {
		if m.key == key {
			return m.value, true
		}
	}
	return nil, false
}

// rubyMaxNesting is JSON.parse's default max_nesting.
const rubyMaxNesting = 100

var errRubyJSON = errors.New("not JSON as Ruby's parser reads it")

// parseRubyJSON is JSON.parse with the json gem's defaults: comments are
// whitespace, NaN and trailing commas are refused, nesting stops at 100.
// Numbers stay json.Number, objects orderedObject.
func parseRubyJSON(text string) (any, error) {
	stripped, err := stripJSONComments(text)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(stripped))
	decoder.UseNumber()
	value, err := decodeValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: data after the value", errRubyJSON)
	}
	return value, nil
}

func decodeValue(decoder *json.Decoder, depth int) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errRubyJSON, err)
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	if depth+1 > rubyMaxNesting {
		return nil, fmt.Errorf("%w: nesting too deep", errRubyJSON)
	}
	switch delim {
	case '[':
		items := []any{}
		for decoder.More() {
			item, err := decodeValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, fmt.Errorf("%w: %v", errRubyJSON, err)
		}
		return items, nil
	case '{':
		object := orderedObject{}
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, fmt.Errorf("%w: %v", errRubyJSON, err)
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, fmt.Errorf("%w: object key", errRubyJSON)
			}
			value, err := decodeValue(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			object = object.set(key, value)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, fmt.Errorf("%w: %v", errRubyJSON, err)
		}
		return object, nil
	}
	return nil, fmt.Errorf("%w: unexpected %v", errRubyJSON, delim)
}

func (o orderedObject) set(key string, value any) orderedObject {
	for i := range o {
		if o[i].key == key {
			o[i].value = value
			return o
		}
	}
	return append(o, member{key, value})
}

// stripJSONComments blanks /* */ and // comments outside strings, which the
// json gem skips as whitespace.
func stripJSONComments(text string) (string, error) {
	if !strings.Contains(text, "/") {
		return text, nil
	}
	var b strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if inString {
			b.WriteByte(c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			b.WriteByte(c)
		case c == '/' && i+1 < len(text) && text[i+1] == '*':
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return "", fmt.Errorf("%w: unterminated comment", errRubyJSON)
			}
			b.WriteByte(' ')
			i += end + 3
		case c == '/' && i+1 < len(text) && text[i+1] == '/':
			end := strings.IndexByte(text[i:], '\n')
			b.WriteByte(' ')
			if end < 0 {
				i = len(text)
			} else {
				i += end - 1
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

// asJSON writes values as ActiveSupport's to_json does: <, > and & escaped
// as \u003c, \u003e and \u0026, other non-ASCII text as it is. Objects are
// []member in order.
func asJSON(value any) []byte {
	var b bytes.Buffer
	writeASJSON(&b, value)
	return b.Bytes()
}

func writeASJSON(b *bytes.Buffer, value any) {
	switch v := value.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(v))
	case int:
		b.WriteString(strconv.Itoa(v))
	case int64:
		b.WriteString(strconv.FormatInt(v, 10))
	case float64:
		b.WriteString(rubyFloat(v))
	case string:
		writeASString(b, v)
	case []string:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeASString(b, item)
		}
		b.WriteByte(']')
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeASJSON(b, item)
		}
		b.WriteByte(']')
	case []member:
		b.WriteByte('{')
		for i, m := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeASString(b, m.key)
			b.WriteByte(':')
			writeASJSON(b, m.value)
		}
		b.WriteByte('}')
	default:
		panic(fmt.Sprintf("asJSON: unsupported %T", value))
	}
}

func writeASString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '<':
			b.WriteString(`\u003c`)
		case r == '>':
			b.WriteString(`\u003e`)
		case r == '&':
			b.WriteString(`\u0026`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	b.WriteByte('"')
}
