package api

import "testing"

func TestFamilyZoneKnowsWhatActiveSupportFinds(t *testing.T) {
	cases := map[string]struct {
		known bool
		name  string
	}{
		"":                   {true, "UTC"},
		"Stockholm":          {true, "Stockholm"},
		"Europe/Stockholm":   {true, "Europe/Stockholm"},
		"Pacific/Kiritimati": {true, "Pacific/Kiritimati"},
		"Mars/Olympus":       {false, "UTC"},
		"Local":              {false, "UTC"},
		" Europe/Paris":      {false, "UTC"},
	}
	for timezone, want := range cases {
		zone := FamilyZone(&timezone)
		if zone.Known != want.known || zone.Name != want.name {
			t.Errorf("FamilyZone(%q) = known %v name %q, want %v %q", timezone, zone.Known, zone.Name, want.known, want.name)
		}
	}
}
