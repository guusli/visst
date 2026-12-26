package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgtype"
)

// Family#resolved_time_zone: a Rails zone name or an IANA one, else UTC.
func familyLocation(timezone *string) *time.Location {
	if timezone == nil || *timezone == "" {
		return time.UTC
	}
	name := *timezone
	if iana, ok := railsTimeZones[name]; ok {
		name = iana
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return location
}

// FamilyLocation is Family#resolved_time_zone, the zone Sync#perform runs in.
func FamilyLocation(timezone *string) *time.Location { return familyLocation(timezone) }

// Date is a calendar day, as Ruby's Date.
type Date struct{ time.Time }

func newDate(year int, month time.Month, day int) Date {
	return Date{time.Date(year, month, day, 0, 0, 0, 0, time.UTC)}
}

func today(location *time.Location) Date {
	now := time.Now().In(location)
	return newDate(now.Year(), now.Month(), now.Day())
}

func (d Date) MarshalJSON() ([]byte, error) { return []byte(`"` + d.String() + `"`), nil }
func (d Date) String() string               { return d.Format(time.DateOnly) }
func (d Date) addDays(n int) Date           { return Date{d.AddDate(0, 0, n)} }
func (d Date) pg() pgtype.Date              { return pgtype.Date{Time: d.Time, Valid: true} }

// addMonths moves like Ruby's Date#>>: the 31st minus a month is the last
// day of that month, not a day into the next one.
func (d Date) addMonths(n int) Date {
	first := newDate(d.Year(), d.Month(), 1).AddDate(0, n, 0)
	day := min(d.Day(), daysIn(first.Year(), first.Month()))
	return newDate(first.Year(), first.Month(), day)
}

func (d Date) beginningOfMonth() Date { return newDate(d.Year(), d.Month(), 1) }
func (d Date) endOfMonth() Date {
	return newDate(d.Year(), d.Month(), daysIn(d.Year(), d.Month()))
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

type Period struct {
	Key       *string `json:"key"`
	StartDate Date    `json:"start_date"`
	EndDate   Date    `json:"end_date"`
}

var errInvalidPeriod = fmt.Errorf("invalid period")

// requestedPeriod is Api::V1::BaseController#requested_period.
func (s *Server) requestedPeriod(r *http.Request, current *Current) (Period, error) {
	query := r.URL.Query()
	start, err := dateParam(query.Get("start_date"), "start_date")
	if err != nil {
		return Period{}, err
	}
	end, err := dateParam(query.Get("end_date"), "end_date")
	if err != nil {
		return Period{}, err
	}
	if start == nil && end == nil {
		key := query.Get("period")
		if key == "" {
			key = current.User.DefaultPeriod
		}
		return s.periodForFamily(r.Context(), key, current)
	}
	if start == nil || end == nil || start.After(end.Time) {
		return Period{}, invalidParam("start_date")
	}
	return Period{StartDate: *start, EndDate: *end}, nil
}

func dateParam(value, name string) (*Date, error) {
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return nil, invalidParam(name)
	}
	date := Date{parsed}
	return &date, nil
}

// Period.for_family
func (s *Server) periodForFamily(ctx context.Context, key string, current *Current) (Period, error) {
	now := today(current.Location)
	family := current.Family
	period := Period{Key: &key, EndDate: now}
	switch key {
	case "last_day":
		period.StartDate = now.addDays(-1)
	case "current_week":
		period.StartDate = now.addDays(-((int(now.Weekday()) + 6) % 7))
	case "last_7_days":
		period.StartDate = now.addDays(-7)
	case "current_month":
		if family.MonthStartDay != 1 {
			period.StartDate = customMonthStart(now, int(family.MonthStartDay))
			period.EndDate = period.StartDate.addMonths(1).addDays(-1)
		} else {
			period.StartDate = now.beginningOfMonth()
		}
	case "last_month":
		if family.MonthStartDay != 1 {
			lastMonthDate := customMonthStart(now, int(family.MonthStartDay)).addDays(-1)
			period.StartDate = customMonthStart(lastMonthDate, int(family.MonthStartDay))
			period.EndDate = period.StartDate.addMonths(1).addDays(-1)
		} else {
			lastMonth := now.addMonths(-1)
			period.StartDate, period.EndDate = lastMonth.beginningOfMonth(), lastMonth.endOfMonth()
		}
	case "last_30_days":
		period.StartDate = now.addDays(-30)
	case "last_90_days":
		period.StartDate = now.addDays(-90)
	case "current_year":
		period.StartDate = newDate(now.Year(), time.January, 1)
	case "last_365_days":
		period.StartDate = now.addDays(-365)
	case "last_5_years":
		period.StartDate = now.addMonths(-60)
	case "last_10_years":
		period.StartDate = now.addMonths(-120)
	case "all_time":
		start, err := s.allTimeStart(ctx, family.ID, now)
		if err != nil {
			return Period{}, err
		}
		period.StartDate = start
	default:
		return Period{}, invalidParam("period")
	}
	return period, nil
}

func customMonthStart(date Date, startDay int) Date {
	if date.Day() >= startDay {
		return newDate(date.Year(), date.Month(), startDay)
	}
	previous := date.addMonths(-1)
	return newDate(previous.Year(), previous.Month(), startDay)
}

// The "all_time" preset: a month before the first transaction, else the
// oldest entry, and five years when that would not reach before today.
func (s *Server) allTimeStart(ctx context.Context, familyID string, now Date) (Date, error) {
	earliest, err := s.queries.EarliestTransactionDate(ctx, familyID)
	if err != nil {
		return Date{}, fmt.Errorf("earliest transaction: %w", err)
	}
	var start Date
	if earliest.Valid {
		start = Date{earliest.Time}.addMonths(-1)
	} else {
		oldest, err := s.queries.OldestEntryDate(ctx, familyID)
		if err != nil {
			return Date{}, fmt.Errorf("oldest entry: %w", err)
		}
		start = now
		if oldest.Valid {
			start = Date{oldest.Time}
		}
	}
	if !start.Before(now.Time) {
		start = now.addMonths(-60)
	}
	return start, nil
}

type paramError struct{ name string }

func (e paramError) Error() string { return fmt.Sprintf(msgInvalidParam, e.name) }

func invalidParam(name string) error { return paramError{name: name} }
