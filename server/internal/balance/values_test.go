package balance

import (
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// Expected values are what Ruby 3 with bigdecimal 3.1 prints (to_s("F")).
func TestFloatToDKeepsSixteenDigitsOfTheShortestForm(t *testing.T) {
	tenth, fifth := 0.1, 0.2
	cases := map[float64]string{
		0.3:                    "0.3",
		tenth + fifth:          "0.3",
		1.0 / 3:                "0.3333333333333333",
		2.0 / 3:                "0.6666666666666666",
		123.456:                "123.456",
		9.87654321e-5:          "0.0000987654321",
		0.12345678901234567890: "0.1234567890123456",
		123456789.123456789:    "123456789.1234567",
		12345678901234567890.0: "12345678901234560000",
		2.5e-10:                "0.00000000025",
		-0.0067891234567891234: "-0.006789123456789123",
		1e16:                   "10000000000000000",
		0:                      "0",
	}
	for f, want := range cases {
		got, err := floatToD(f)
		if err != nil {
			t.Fatalf("%v: %v", f, err)
		}
		if !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("floatToD(%v) = %s, want %s", f, got, want)
		}
	}
}

func TestStringToDReadsLooselyAsBigDecimal(t *testing.T) {
	cases := map[string]string{
		"1__0": "1", "1_": "1", "_1": "0", "1.2.3": "1.2", "1e": "1", "1e+": "1", "+.5": "0.5",
		"1d2": "100", "  -3.5abc": "-3.5", "5.": "5", ".": "0", "-": "0", "1e2_0": "1e20",
		"1_000_000.25": "1000000.25", "\n 2": "2", "1.5e-3x": "0.0015", "0x10": "0", "1,5": "1",
		"1E5": "100000", "١٢": "0", "0.5_5abc": "0.55",
	}
	for s, want := range cases {
		got, err := stringToD(s)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("stringToD(%q) = %s, want %s", s, got, want)
		}
	}
	if _, err := stringToD(" NaN"); !errors.Is(err, errNaN) {
		t.Errorf("NaN: %v", err)
	}
	if _, err := stringToD("Infinity"); err == nil {
		t.Error("Infinity: no error")
	}
}

func TestCustomRateIsReadAsMoneyExchangeToReadsIt(t *testing.T) {
	cases := []struct {
		raw             string
		present, usable bool
		value           string
		fails           bool
	}{
		{raw: ""},
		{raw: "false"},
		{raw: "[]"},
		{raw: "{}"},
		{raw: `"  "`},
		{raw: `""`},
		{raw: "2", present: true, usable: true, value: "2"},
		{raw: "123456789012345678901234567890", present: true, usable: true, value: "123456789012345678901234567890"},
		{raw: "0.0067891234567891234", present: true, usable: true, value: "0.006789123456789123"},
		{raw: "1e-3", present: true, usable: true, value: "0.001"},
		{raw: `"0.5_5abc"`, present: true, usable: true, value: "0.55"},
		{raw: `"NaN"`, present: true},
		{raw: "0", present: true, usable: true, value: "0"},
		{raw: "true", present: true, fails: true},
		{raw: "[1]", present: true, fails: true},
		{raw: `{"a": 1}`, present: true, fails: true},
	}
	for _, c := range cases {
		value, present, usable, err := customRateToD(c.raw)
		if (err != nil) != c.fails || present != c.present || usable != c.usable {
			t.Errorf("%s: present %v usable %v err %v", c.raw, present, usable, err)
			continue
		}
		if c.value != "" && !value.Equal(decimal.RequireFromString(c.value)) {
			t.Errorf("%s: %s, want %s", c.raw, value, c.value)
		}
	}
}

func TestColumnValueRoundsHalfAwayFromZero(t *testing.T) {
	cases := map[string]string{
		"2.00005": "2.0001", "-2.00005": "-2.0001", "0.12344999999999999": "0.1234", "1.00004999999999999999": "1",
	}
	for in, want := range cases {
		n := columnValue(decimal.RequireFromString(in))
		got := decimal.NewFromBigInt(n.Int, n.Exp)
		if !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestDates(t *testing.T) {
	d := NewDate(1901, time.March, 1)
	if d.String() != "1901-03-01" || (d+365).String() != "1902-03-01" {
		t.Fatalf("%s", d)
	}
	parsed, err := ParseDate("2026-12-26")
	if err != nil || parsed != NewDate(2026, time.December, 26) {
		t.Fatalf("%v %v", parsed, err)
	}
	kiritimati, err := time.LoadLocation("Pacific/Kiritimati")
	if err != nil {
		t.Skip(err)
	}
	at := time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)
	if DateIn(at, kiritimati) != NewDate(2026, time.December, 27) {
		t.Errorf("DateIn: %s", DateIn(at, kiritimati))
	}
}
