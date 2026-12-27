package db

import (
	"io/fs"
	"os"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

var migrationName = regexp.MustCompile(`^migrations/(\d{14})_[a-z0-9_]+\.sql$`)

func TestMigrationNames(t *testing.T) {
	names, err := fs.Glob(migrations, "migrations/*")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, name := range names {
		match := migrationName.FindStringSubmatch(name)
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

// TestMigrate needs TEST_DATABASE_URL, an empty throwaway database.
func TestMigrate(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for range 2 {
		if err := Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	var users, jobs int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM go_jobs.jobs)").Scan(&users, &jobs); err != nil {
		t.Error(err)
	}
}
