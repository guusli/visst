package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	railsSide = "rails"
	goSide    = "go"
)

// side is one implementation under comparison with the database copy and
// Redis DB it writes to.
type side struct {
	name  string
	db    *pgxpool.Pool
	redis *redis.Client
}

// checkTargets refuses databases without the snapshot (so never the
// original) and the Redis DB the spike Rails uses.
func (s *side) checkTargets(ctx context.Context, sourceDB string) error {
	var database string
	var hasSnapshot bool
	err := s.db.QueryRow(ctx, `SELECT current_database(),
		EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'reset' AND pronamespace = 'writecompare'::regnamespace)`).
		Scan(&database, &hasSnapshot)
	if err != nil {
		return fmt.Errorf("%s database: %w", s.name, err)
	}
	if database == sourceDB {
		return fmt.Errorf("%s database is %s, the original: point it at a copy (wc.sh create-dbs)", s.name, database)
	}
	if !hasSnapshot {
		return fmt.Errorf("%s database %s has no writecompare snapshot: run wc.sh create-dbs", s.name, database)
	}
	if s.redis.Options().DB == 0 {
		return fmt.Errorf("%s Redis is DB 0, which the spike Rails uses: give a DB number of its own", s.name)
	}
	return s.redis.Ping(ctx).Err()
}

func (s *side) snapshotDigest(ctx context.Context) (string, error) {
	var digest string
	err := s.db.QueryRow(ctx, `SELECT writecompare.snapshot_digest()`).Scan(&digest)
	return digest, err
}

func (s *side) snapshotUUIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT writecompare.snapshot_uuids()`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *side) reset(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `SELECT writecompare.reset()`); err != nil {
		return fmt.Errorf("%s reset: %w", s.name, err)
	}
	return nil
}

func (s *side) runSQL(ctx context.Context, sql string) error {
	if strings.TrimSpace(sql) == "" {
		return nil
	}
	if _, err := s.db.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("%s setup SQL: %w", s.name, err)
	}
	return nil
}

func (s *side) flushRedis(ctx context.Context) error {
	if err := s.redis.FlushDB(ctx).Err(); err != nil {
		return fmt.Errorf("%s flush Redis: %w", s.name, err)
	}
	return nil
}
