package db

import (
	"io/fs"
	"regexp"
	"testing"
)

func TestMigrationNames(t *testing.T) {
	names, err := fs.Glob(migrations, "migrations/*")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, name := range names {
		match := regexp.MustCompile(`^migrations/(\d{14})_[a-z0-9_]+\.sql$`).FindStringSubmatch(name)
		if match == nil {
			t.Errorf("%s: want <14 digit timestamp>_<what it does>.sql", name)
			continue
		}
		if seen[match[1]] || match[1] <= baselineVersion {
			t.Errorf("%s: the timestamp is taken or older than the baseline", name)
		}
		seen[match[1]] = true
	}
}
