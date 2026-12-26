package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cron is a five-field cron line with an optional IANA zone, as
// sidekiq-cron stores them ("0 3 * * *", "22 2 * * * Europe/Stockholm").
// Without a zone it is read in UTC, the zone of the Sidekiq containers.
type Cron struct {
	source   string
	minutes  [60]bool
	hours    [24]bool
	days     [32]bool
	months   [13]bool
	weekdays [7]bool
	daysAll  bool
	wdaysAll bool
	location *time.Location
}

// ParseCron reads the subset of cron syntax the schedule uses: *, numbers,
// ranges, steps and lists.
func ParseCron(line string) (*Cron, error) {
	fields := strings.Fields(line)
	if len(fields) != 5 && len(fields) != 6 {
		return nil, fmt.Errorf("cron %q: want 5 fields and an optional zone", line)
	}
	c := &Cron{source: line, location: time.UTC}
	if len(fields) == 6 {
		location, err := time.LoadLocation(fields[5])
		if err != nil {
			return nil, fmt.Errorf("cron %q: %w", line, err)
		}
		c.location = location
	}
	specs := []struct {
		set      func(int)
		min, max int
	}{
		{func(v int) { c.minutes[v] = true }, 0, 59},
		{func(v int) { c.hours[v] = true }, 0, 23},
		{func(v int) { c.days[v] = true }, 1, 31},
		{func(v int) { c.months[v] = true }, 1, 12},
		{func(v int) { c.weekdays[v%7] = true }, 0, 7},
	}
	for i, spec := range specs {
		if err := parseField(fields[i], spec.min, spec.max, spec.set); err != nil {
			return nil, fmt.Errorf("cron %q: %w", line, err)
		}
	}
	c.daysAll = fields[2] == "*"
	c.wdaysAll = fields[4] == "*"
	return c, nil
}

func parseField(field string, min, max int, set func(int)) error {
	for _, part := range strings.Split(field, ",") {
		rangePart, stepPart, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepPart)
			if err != nil || n <= 0 {
				return fmt.Errorf("bad step in %q", part)
			}
			step = n
		}
		low, high := min, max
		if rangePart != "*" {
			from, to, isRange := strings.Cut(rangePart, "-")
			var err error
			if low, err = strconv.Atoi(from); err != nil {
				return fmt.Errorf("bad value in %q", part)
			}
			high = low
			if isRange {
				if high, err = strconv.Atoi(to); err != nil {
					return fmt.Errorf("bad range in %q", part)
				}
			} else if hasStep {
				high = max
			}
		}
		if low < min || high > max || low > high {
			return fmt.Errorf("%q out of range %d-%d", part, min, max)
		}
		for v := low; v <= high; v += step {
			set(v)
		}
	}
	return nil
}

func (c *Cron) String() string { return c.source }

// matches says whether the minute starting at t is a tick: its wall clock
// in the cron's zone matches. Day of month and weekday combine as in cron:
// either one when both are restricted.
func (c *Cron) matches(t time.Time) bool {
	local := t.In(c.location)
	if !c.minutes[local.Minute()] || !c.hours[local.Hour()] || !c.months[int(local.Month())] {
		return false
	}
	day, weekday := c.days[local.Day()], c.weekdays[int(local.Weekday())]
	switch {
	case c.daysAll && c.wdaysAll:
		return true
	case c.daysAll:
		return weekday
	case c.wdaysAll:
		return day
	default:
		return day || weekday
	}
}

// maxLookBack bounds the search for a previous tick: the schedule's
// lines tick at least once a week.
const maxLookBack = 400 * 24 * time.Hour

// Previous is fugit's previous_time, which sidekiq-cron calls last_time:
// the latest tick strictly before now, counted in whole seconds. Ticks are
// whole minutes of the zone's wall clock, so a local time skipped by a
// daylight saving change does not tick that day and one repeated ticks
// twice, as fugit does.
func (c *Cron) Previous(now time.Time) (time.Time, error) {
	limit := now.Truncate(time.Second)
	candidate := limit.Truncate(time.Minute)
	if !candidate.Before(limit) {
		candidate = candidate.Add(-time.Minute)
	}
	for earliest := limit.Add(-maxLookBack); !candidate.Before(earliest); candidate = candidate.Add(-time.Minute) {
		if c.matches(candidate) {
			return candidate.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("cron %q: no tick in the %s before %s", c.source, maxLookBack, now)
}
