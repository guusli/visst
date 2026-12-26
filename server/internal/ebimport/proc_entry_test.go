package ebimport

import "testing"

func TestWholeWordMatch(t *testing.T) {
	cases := []struct {
		line, name string
		want       bool
	}{
		{"BILLA DANKT 0007114", "Billa", true},
		{"NAME IT", "IT", true},
		{"NAMEIT", "IT", false},
		{"A+B (Café) Stockholm", "A+B (Café)", true},
		{"xA+B (Café)", "A+B (Café)", false},
		{"Billas", "Billa", false},
		{"Billas Billa", "Billa", true},
		{"Göteborg", "teborg", false},
	}
	for _, c := range cases {
		if got := wholeWordMatch(c.line, c.name); got != c.want {
			t.Errorf("wholeWordMatch(%q, %q) = %v, want %v", c.line, c.name, got, c.want)
		}
	}
}

func TestNameWords(t *testing.T) {
	cases := map[string]string{
		"Corner Bistro #12 Main": "corner bistro 12",
		"  Café  de Paris":       "caf de paris",
		"!!!":                    "",
	}
	for in, want := range cases {
		if got := nameWords(in); got != want {
			t.Errorf("nameWords(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTruncate(t *testing.T) {
	long := ""
	for i := 0; i < 120; i++ {
		long += "é"
	}
	if got := truncate(long, 100, "..."); len([]rune(got)) != 100 || got[len(got)-3:] != "..." {
		t.Errorf("truncate with omission: %q", got)
	}
	if got := truncate(long, 100, ""); len([]rune(got)) != 100 {
		t.Errorf("truncate without omission: %d runes", len([]rune(got)))
	}
	if got := truncate("short", 100, "..."); got != "short" {
		t.Errorf("truncate short: %q", got)
	}
}

func TestDescriptiveRemittance(t *testing.T) {
	cases := map[string]bool{
		"Reference 0394676":        false,
		"Faktura nr 12345":         false,
		"OCR: 4711":                false,
		"Reference letters":        true,
		"52220151204 092408560500": false,
		"474836 XXXXXX 6879":       false,
		"Kaffebaren Göteborg":      true,
	}
	for in, want := range cases {
		if got := descriptiveRemittance(in); got != want {
			t.Errorf("descriptiveRemittance(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestBooleanCast(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{nil, false}, {true, true}, {false, false}, {"false", false}, {"0", false}, {"", false},
		{"no", true}, {Number{Text: "0"}, false}, {Number{Text: "0.0", Float: true}, true},
	}
	for _, c := range cases {
		if got := booleanCast(c.in); got != c.want {
			t.Errorf("booleanCast(%#v) = %v, want %v", c.in, got, c.want)
		}
	}
}
