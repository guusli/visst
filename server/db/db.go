// Package db holds the database schema and brings a database up to it.
//
// schema.sql is the schema as Rails left it and doesn't change again. Every
// later change is a file in migrations, named <timestamp>_<what it does>.sql.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// baselineVersion is the Rails migration that schema.sql ends with.
const baselineVersion = "20261209100000"

// migrateLock keeps two servers that start together from migrating at once.
const migrateLock = 7_640_113_402

//go:embed schema.sql
var baseline string

//go:embed migrations/*.sql
var migrations embed.FS

// Migrate gives an empty database the schema and applies the migrations that
// the database lacks, all or nothing.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(migrateLock)); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		if err := ensureBaseline(ctx, tx); err != nil {
			return err
		}
		return applyMigrations(ctx, tx, migrations)
	})
	if err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	return nil
}

func ensureBaseline(ctx context.Context, tx pgx.Tx) error {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&exists); err != nil {
		return fmt.Errorf("look for the schema: %w", err)
	}
	if exists {
		current, err := applied(ctx, tx, baselineVersion)
		if err != nil {
			return err
		}
		if !current {
			return errors.New("the database is from an older Rails version: start the last Rails version once to update it, then this one")
		}
		return nil
	}
	slog.Info("creating the database schema")
	// The dump changes settings of the connection, which goes back to the pool.
	if _, err := tx.Exec(ctx, baseline+"\nRESET ALL;"); err != nil {
		return fmt.Errorf("create the schema: %w", err)
	}
	return record(ctx, tx, baselineVersion)
}

func applyMigrations(ctx context.Context, tx pgx.Tx, files fs.FS) error {
	names, err := fs.Glob(files, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	for _, name := range names {
		version, _, _ := strings.Cut(strings.TrimPrefix(name, "migrations/"), "_")
		done, err := applied(ctx, tx, version)
		if err != nil {
			return err
		}
		if done {
			continue
		}
		statements, err := fs.ReadFile(files, name)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		slog.Info("migrating the database", "file", name)
		if _, err := tx.Exec(ctx, string(statements)); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
		if err := record(ctx, tx, version); err != nil {
			return err
		}
	}
	return nil
}

// Applied migrations are recorded in the table Rails kept them in.
func applied(ctx context.Context, tx pgx.Tx, version string) (bool, error) {
	var found bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version = $1)", version).Scan(&found); err != nil {
		return false, fmt.Errorf("look up migration %s: %w", version, err)
	}
	return found, nil
}

func record(ctx context.Context, tx pgx.Tx, version string) error {
	if _, err := tx.Exec(ctx, "INSERT INTO public.schema_migrations (version) VALUES ($1)", version); err != nil {
		return fmt.Errorf("record migration %s: %w", version, err)
	}
	return nil
}
