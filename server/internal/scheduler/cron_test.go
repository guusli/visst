package scheduler

import (
	"bufio"
	"compress/gzip"
	"os"
	"strings"
	"testing"
	"time"
)

// TestPreviousMatchesFugit checks Previous against fugit's previous_time
// (testdata/fugit_previous.rb) for the schedule's lines and zones across
// the 2026 daylight saving changes: Stockholm's 02:30 does not tick on the
// spring change and ticks twice on the autumn one, as in fugit.
func TestPreviousMatchesFugit(t *testing.T) {
	file, err := os.Open("testdata/fugit_previous.txt.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	crons := map[string]*Cron{}
	scanner := bufio.NewScanner(reader)
	checked := 0
	for scanner.Scan() {
		parts := strings.Split(scanner.Text(), "|")
		if len(parts) != 3 {
			t.Fatalf("bad line %q", scanner.Text())
		}
		cron, ok := crons[parts[0]]
		if !ok {
			if cron, err = ParseCron(parts[0]); err != nil {
				t.Fatal(err)
			}
			crons[parts[0]] = cron
		}
		now, want := mustTime(t, parts[1]), mustTime(t, parts[2])
		got, err := cron.Previous(now)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Equal(want) {
			t.Errorf("%s at %s: got %s, fugit %s", parts[0], parts[1], got.Format(time.RFC3339), parts[2])
		}
		checked++
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if checked < 10000 {
		t.Fatalf("only %d cases", checked)
	}
}

func TestPreviousCountsWholeSeconds(t *testing.T) {
	cron, err := ParseCron("0 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	tick := time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		now  time.Time
		want time.Time
	}{
		{tick, tick.Add(-time.Hour)},
		{tick.Add(500 * time.Millisecond), tick.Add(-time.Hour)},
		{tick.Add(time.Second), tick},
		{tick.Add(-500 * time.Millisecond), tick.Add(-time.Hour)},
	} {
		got, err := cron.Previous(c.now)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Equal(c.want) {
			t.Errorf("at %s: got %s, want %s", c.now.Format(time.RFC3339Nano), got, c.want)
		}
	}
}

func TestParseCronRejects(t *testing.T) {
	for _, line := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "0 3 * * * Mars/Olympus", "a * * * *"} {
		if _, err := ParseCron(line); err == nil {
			t.Errorf("%q parsed", line)
		}
	}
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
