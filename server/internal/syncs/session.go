package syncs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB is what a pgx connection and a pgx transaction have in common.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// session is one database connection as Active Record uses it in a job: the
// statements of a sync run on it, the execution lock is held on it, and
// transactions nest as AR's do. A transaction inside another joins it, and
// the after-commit work registered inside runs once the outermost one
// commits; requires_new nests a savepoint.
type session struct {
	conn        DB
	tx          pgx.Tx
	afterCommit []afterCommitWork
	clock       func() time.Time
}

type afterCommitWork struct {
	key  string
	work func(ctx context.Context) error
}

func newSession(conn DB, clock func() time.Time) *session {
	if clock == nil {
		clock = time.Now
	}
	return &session{conn: conn, clock: clock}
}

// db is the open transaction, or the connection outside one.
func (s *session) db() DB {
	if s.tx != nil {
		return s.tx
	}
	return s.conn
}

// now is Time.current as Rails stores it: UTC, to the microsecond.
func (s *session) now() time.Time {
	return s.clock().UTC().Truncate(time.Microsecond)
}

// transaction is ActiveRecord::Base.transaction: joins an open transaction,
// otherwise begins one, commits it and then runs the after-commit work.
func (s *session) transaction(ctx context.Context, work func() error) error {
	if s.tx != nil {
		return work()
	}
	tx, err := s.conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	s.tx = tx
	err = work()
	s.tx = nil
	if err != nil {
		s.afterCommit = nil
		return errors.Join(err, rollback(ctx, tx))
	}
	if err := tx.Commit(ctx); err != nil {
		s.afterCommit = nil
		return fmt.Errorf("commit: %w", err)
	}
	return s.runAfterCommit(ctx)
}

// savepoint is transaction(requires_new: true): work that fails is rolled
// back to the savepoint, leaving the outer transaction usable.
func (s *session) savepoint(ctx context.Context, work func() error) error {
	if s.tx == nil {
		return s.transaction(ctx, work)
	}
	outer := s.tx
	inner, err := outer.Begin(ctx)
	if err != nil {
		return fmt.Errorf("savepoint: %w", err)
	}
	s.tx = inner
	err = work()
	s.tx = outer
	if err != nil {
		return errors.Join(err, rollback(ctx, inner))
	}
	if err := inner.Commit(ctx); err != nil {
		return fmt.Errorf("release savepoint: %w", err)
	}
	return nil
}

// afterCommitOnce registers work for after the outermost commit (straight
// away outside a transaction). Work with a key already registered in the
// same transaction runs once, as AR runs a record's after_commit once.
func (s *session) afterCommitOnce(ctx context.Context, key string, work func(ctx context.Context) error) error {
	if s.tx == nil {
		return work(ctx)
	}
	if key != "" {
		for _, registered := range s.afterCommit {
			if registered.key == key {
				return nil
			}
		}
	}
	s.afterCommit = append(s.afterCommit, afterCommitWork{key: key, work: work})
	return nil
}

func (s *session) runAfterCommit(ctx context.Context) error {
	pending := s.afterCommit
	s.afterCommit = nil
	var errs []error
	for _, item := range pending {
		if err := item.work(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// close ends the connection, which releases every session lock it holds.
func (s *session) close(ctx context.Context) error {
	closer, ok := s.conn.(interface{ Close(context.Context) error })
	if !ok {
		return fmt.Errorf("the connection cannot be closed")
	}
	return closer.Close(ctx)
}

func rollback(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		slog.Error("rollback", "err", err)
		return fmt.Errorf("rollback: %w", err)
	}
	return nil
}
