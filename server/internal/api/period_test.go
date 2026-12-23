package api

import (
	"testing"
	"time"
)

func TestAddMonthsClampsLikeRuby(t *testing.T) {
	cases := []struct {
		from   Date
		months int
		want   string
	}{
		{newDate(2026, time.March, 31), -1, "2026-02-28"},
		{newDate(2024, time.February, 29), -60, "2019-02-28"},
		{newDate(2026, time.January, 31), 1, "2026-02-28"},
		{newDate(2026, time.December, 15), 1, "2027-01-15"},
	}
	for _, c := range cases {
		if got := c.from.addMonths(c.months).String(); got != c.want {
			t.Errorf("%s %+d months: got %s, want %s", c.from, c.months, got, c.want)
		}
	}
}

func TestCustomMonthStart(t *testing.T) {
	if got := customMonthStart(newDate(2026, time.December, 23), 25).String(); got != "2026-11-25" {
		t.Errorf("got %s", got)
	}
	if got := customMonthStart(newDate(2026, time.December, 25), 25).String(); got != "2026-12-25" {
		t.Errorf("got %s", got)
	}
}

func TestFamilyLocationAcceptsRailsAndIANANames(t *testing.T) {
	for name, want := range map[string]string{"Stockholm": "Europe/Stockholm", "Europe/Oslo": "Europe/Oslo", "Nowhere": "UTC", "": "UTC"} {
		if got := familyLocation(&name).String(); got != want {
			t.Errorf("%q: got %s, want %s", name, got, want)
		}
	}
}

func TestRoundIsHalfAwayFromZero(t *testing.T) {
	if got := round(2.5, 0); got != 3 {
		t.Errorf("got %v", got)
	}
	if got := round(-2.5, 0); got != -3 {
		t.Errorf("got %v", got)
	}
}
