package api

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgtype"
)

// railsTime is a timestamp as ActiveSupport renders it in JSON: in the
// request's time zone, with milliseconds, and Z only for UTC itself.
func railsTime(t time.Time, location *time.Location) string {
	local := t.In(location)
	stamp := local.Format("2006-01-02T15:04:05.000")
	if name, _ := local.Zone(); name == "UTC" || name == "UCT" {
		return stamp + "Z"
	}
	return stamp + local.Format("-07:00")
}

func optionalRailsTime(t pgtype.Timestamp, location *time.Location) *string {
	if !t.Valid {
		return nil
	}
	stamp := railsTime(t.Time, location)
	return &stamp
}

// pgTimestamp is a time as Rails stores it: UTC in a column without zone.
func pgTimestamp(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

// railsNow is Time.current as Rails stores it, to the microsecond.
func railsNow() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// rubyBlank is String#blank?: empty or only whitespace.
func rubyBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// rubyPresent is Object#present? for values read from YAML or the environment.
func rubyPresent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return !rubyBlank(v)
	case bool:
		return v
	default:
		return true
	}
}

// rubyToI is String#to_i: leading whitespace, an optional sign, then digits
// with single underscores between them; anything else ends the number.
func rubyToI(s string) int64 {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	negative := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		negative = s[0] == '-'
		s = s[1:]
	}
	var n int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' && i > 0 && i+1 < len(s) && isDigit(s[i-1]) && isDigit(s[i+1]) {
			continue
		}
		if !isDigit(c) {
			break
		}
		n = n*10 + int64(c-'0')
	}
	if negative {
		return -n
	}
	return n
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// errLeaveToRails marks a request Go does not answer exactly as Rails does,
// so Rails answers it instead.
var errLeaveToRails = errors.New("left to Rails")

var errNoRails = errors.New("this case is left to Rails, but RAILS_URL is not set")

// answerByRails hands a request Go does not answer exactly over to Rails.
func (s *Server) answerByRails(w http.ResponseWriter, r *http.Request) {
	if s.rails == nil {
		internalError(w, r, errNoRails)
		return
	}
	s.rails.ServeHTTP(w, r)
}
