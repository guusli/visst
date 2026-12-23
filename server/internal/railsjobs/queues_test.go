package railsjobs

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	classPattern = regexp.MustCompile(`(?m)^class (\S+) < (\S+)`)
	queuePattern = regexp.MustCompile(`(?m)^\s*queue_as :(\w+)`)
)

// TestQueuesMatchJobSources reads app/jobs and checks every job's queue_as.
func TestQueuesMatchJobSources(t *testing.T) {
	files, err := filepath.Glob("../../../app/jobs/**.rb")
	if err != nil {
		t.Fatal(err)
	}
	nested, err := filepath.Glob("../../../app/jobs/*/*.rb")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, nested...)
	if len(files) == 0 {
		t.Skip("app/jobs not found next to server/")
	}
	seen := map[string]bool{}
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		class := classPattern.FindSubmatch(source)
		if class == nil || string(class[1]) == "ApplicationJob" {
			continue
		}
		want := "low_priority"
		if queue := queuePattern.FindSubmatch(source); queue != nil {
			want = string(queue[1])
		}
		name := string(class[1])
		seen[name] = true
		if got, ok := QueueFor(name); !ok || got != want {
			t.Errorf("%s (%s): QueueFor gives %q, queue_as is %q", name, strings.TrimPrefix(file, "../../../"), got, want)
		}
	}
	for name := range queues {
		if !seen[name] {
			t.Errorf("QueueFor knows %s, which app/jobs no longer has", name)
		}
	}
}
