package exchangerates

import (
	"bufio"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/shopspring/decimal"
)

// testdata/ruby_values.jsonl is what Ruby (bigdecimal 3.3, Rails 8.1) makes
// of provider Floats: Float#to_s, Float#to_d, the importer's inverse, a
// BigDecimal times the Float, and the decimal column's cast.
func TestValuesAgainstRuby(t *testing.T) {
	file, err := os.Open("testdata/ruby_values.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	checked := 0
	for scanner.Scan() {
		var want struct {
			Float        string `json:"float"`
			ToS          string `json:"to_s"`
			ToD          string `json:"to_d"`
			Inverse      string `json:"inverse"`
			ValidInverse bool   `json:"valid_inverse"`
			Mult         string `json:"mult"`
			Cast         string `json:"cast"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &want); err != nil {
			t.Fatal(err)
		}
		f, err := strconv.ParseFloat(want.Float, 64)
		if err != nil {
			t.Fatal(err)
		}
		if f == 0 {
			continue
		}
		value := FloatValue(f)
		if got := rubyFloatToS(f); got != want.ToS {
			t.Errorf("Float#to_s(%s) = %s, want %s", want.Float, got, want.ToS)
		}
		stored, err := columnTextOf(value)
		if err != nil || stored != want.Cast || stored != want.ToD {
			t.Errorf("stored %s = %s (%v), want %s", want.Float, stored, err, want.Cast)
		}
		inverse, ok, err := inverseRate(value)
		if err != nil || ok != want.ValidInverse || columnText(inverse) != want.Inverse {
			t.Errorf("inverse of %s = %s %v (%v), want %s %v", want.Float, columnText(inverse), ok, err, want.Inverse, want.ValidInverse)
		}
		d, _ := value.Decimal()
		if got := columnText(decimal.RequireFromString("123.4567").Mul(d)); got != want.Mult {
			t.Errorf("123.4567 * %s = %s, want %s", want.Float, got, want.Mult)
		}
		checked++
	}
	if checked < 500 {
		t.Fatalf("checked %d values", checked)
	}
}

func TestRubyStringToF(t *testing.T) {
	cases := map[string]float64{
		"1.5": 1.5, "  2": 2, "0.95abc": 0.95, ".5": 0.5, "1_000.5": 1000.5, "abc": 0, "": 0,
		"-3e2x": -300, "1e": 1, "1.": 1, "+7": 7, "1__0": 1,
	}
	for input, want := range cases {
		if got := rubyStringToF(input); got != want {
			t.Errorf("%q.to_f = %v, want %v", input, got, want)
		}
	}
}

func TestRubyDateParse(t *testing.T) {
	for _, input := range []string{"2026-01-02", "2026-01-02T00:00:00Z", "20260102", " 2026-1-2 "} {
		if got, err := rubyDateParse(input); err != nil || got.String() != "2026-01-02" {
			t.Errorf("Date.parse(%q) = %v, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "2026-02-30", "soon"} {
		if _, err := rubyDateParse(input); err == nil {
			t.Errorf("Date.parse(%q) should fail", input)
		}
	}
}
