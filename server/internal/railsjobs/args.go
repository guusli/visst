package railsjobs

import (
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// GlobalID is an Active Record argument: Rails passes the record's GlobalID
// and the job loads it again. Model is the record's class name (for single
// table inheritance the subclass, as record.class.name gives it).
type GlobalID struct {
	App   string
	Model string
	ID    string
}

// Record is the GlobalID of a record of this app.
func Record(model, id string) GlobalID {
	return GlobalID{App: DefaultApp, Model: model, ID: id}
}

func (g GlobalID) URI() string {
	return "gid://" + g.App + "/" + g.Model + "/" + g.ID
}

// Pair is one entry of a Ruby Hash. Its key is a Symbol unless StringKey is
// set: Ruby code mostly writes `{ from: "EUR" }`, which has symbol keys.
type Pair struct {
	Key       string
	Value     any
	StringKey bool
}

// Hash is a Ruby Hash, in insertion order.
type Hash []Pair

// Kwargs are keyword arguments (`perform_later(sync, balances_only: true)`),
// passed as the last argument.
type Kwargs []Pair

// IndifferentHash is an ActiveSupport::HashWithIndifferentAccess (and
// ActionController::Parameters, which Rails serializes the same way). Its
// keys are strings.
type IndifferentHash []Pair

// Symbol is a Ruby Symbol value, such as :full.
type Symbol string

// Date is a Ruby Date.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

func DateOf(t time.Time) Date {
	return Date{Year: t.Year(), Month: t.Month(), Day: t.Day()}
}

// TimeWithZone is an ActiveSupport::TimeWithZone, as Time.current and
// Time.zone.now give. Time's location is the zone: Etc/UTC for UTC.
type TimeWithZone struct {
	Time time.Time
}

// A time.Time argument is serialized as a Ruby Time, a decimal.Decimal as a
// BigDecimal. Strings, booleans, nil, integers, floats and slices of these
// pass as they are, as in Rails; a *big.Int is a Ruby Integer too big for int64.

const (
	globalIDKey            = "_aj_globalid"
	symbolKeysKey          = "_aj_symbol_keys"
	ruby2KeywordsKey       = "_aj_ruby2_keywords"
	indifferentAccessKey   = "_aj_hash_with_indifferent_access"
	objectSerializerKey    = "_aj_serialized"
	symbolSerializer       = "ActiveJob::Serializers::SymbolSerializer"
	dateSerializer         = "ActiveJob::Serializers::DateSerializer"
	timeSerializer         = "ActiveJob::Serializers::TimeSerializer"
	timeWithZoneSerializer = "ActiveJob::Serializers::TimeWithZoneSerializer"
	bigDecimalSerializer   = "ActiveJob::Serializers::BigDecimalSerializer"
)

var reservedKeys = map[string]bool{
	globalIDKey: true, symbolKeysKey: true, ruby2KeywordsKey: true,
	indifferentAccessKey: true, objectSerializerKey: true,
}

// serializeArguments does what ActiveJob::Arguments.serialize does.
func serializeArguments(args []any) ([]any, error) {
	out := make([]any, len(args))
	for i, arg := range args {
		serialized, err := serializeArgument(arg)
		if err != nil {
			return nil, fmt.Errorf("argument %d: %w", i, err)
		}
		out[i] = serialized
	}
	return out, nil
}

func serializeArgument(arg any) (any, error) {
	switch v := arg.(type) {
	case nil, bool, string, int, int64, float64, *big.Int:
		return v, nil
	case int32:
		return int64(v), nil
	case GlobalID:
		return object{{globalIDKey, v.URI()}}, nil
	case Hash:
		return serializeHash(v, symbolKeysKey)
	case Kwargs:
		return serializeHash(Hash(v), ruby2KeywordsKey)
	case IndifferentHash:
		return serializeIndifferentHash(v)
	case Symbol:
		return serialized(symbolSerializer, member{"value", string(v)}), nil
	case Date:
		return serialized(dateSerializer, member{"value", fmt.Sprintf("%04d-%02d-%02d", v.Year, v.Month, v.Day)}), nil
	case time.Time:
		return serialized(timeSerializer, member{"value", rubyISO8601(v, v.Location() == time.UTC)}), nil
	case TimeWithZone:
		return serializeTimeWithZone(v), nil
	case decimal.Decimal:
		return serialized(bigDecimalSerializer, member{"value", bigDecimalString(v)}), nil
	case []any:
		return serializeArguments(v)
	}
	return serializeSlice(arg)
}

// serializeSlice takes typed slices such as []string.
func serializeSlice(arg any) (any, error) {
	value := reflect.ValueOf(arg)
	if value.Kind() != reflect.Slice {
		return nil, fmt.Errorf("railsjobs: unsupported argument type %T", arg)
	}
	items := make([]any, value.Len())
	for i := range items {
		items[i] = value.Index(i).Interface()
	}
	return serializeArguments(items)
}

func serializeHash(hash Hash, markerKey string) (any, error) {
	result, symbolKeys, err := serializeHashMembers(hash)
	if err != nil {
		return nil, err
	}
	return append(result, member{markerKey, symbolKeys}), nil
}

func serializeIndifferentHash(hash IndifferentHash) (any, error) {
	result, _, err := serializeHashMembers(Hash(hash))
	if err != nil {
		return nil, err
	}
	return append(result, member{indifferentAccessKey, true}), nil
}

func serializeHashMembers(hash Hash) (object, []any, error) {
	result := make(object, 0, len(hash)+1)
	symbolKeys := []any{}
	for _, pair := range hash {
		if reservedKeys[pair.Key] {
			return nil, nil, fmt.Errorf("railsjobs: hash key %q is reserved by Active Job", pair.Key)
		}
		value, err := serializeArgument(pair.Value)
		if err != nil {
			return nil, nil, fmt.Errorf("key %q: %w", pair.Key, err)
		}
		result = append(result, member{pair.Key, value})
		if !pair.StringKey {
			symbolKeys = append(symbolKeys, pair.Key)
		}
	}
	return result, symbolKeys, nil
}

func serializeTimeWithZone(t TimeWithZone) any {
	zone := t.Time.Location().String()
	if zone == "UTC" {
		zone = "Etc/UTC"
	}
	_, offset := t.Time.Zone()
	return serialized(timeWithZoneSerializer,
		member{"value", rubyISO8601(t.Time, offset == 0)},
		member{"time_zone", zone})
}

func serialized(serializer string, members ...member) object {
	return append(object{{objectSerializerKey, serializer}}, members...)
}

// rubyISO8601 is Time#iso8601(9): nanoseconds, and Z for UTC or the offset.
func rubyISO8601(t time.Time, zulu bool) string {
	if zulu {
		return t.Format("2006-01-02T15:04:05.000000000") + "Z"
	}
	return t.Format("2006-01-02T15:04:05.000000000-07:00")
}

// bigDecimalString is BigDecimal#to_s with Active Support loaded ("F"
// format): 12.5, 12.0, -0.001.
func bigDecimalString(d decimal.Decimal) string {
	text := d.String()
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

// ArgumentsJSON is the "arguments" array Active Job writes for args.
func ArgumentsJSON(args []any) ([]byte, error) {
	arguments, err := serializeArguments(args)
	if err != nil {
		return nil, err
	}
	return encodeJSON(arguments)
}
