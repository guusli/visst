package ebimport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

// conn is a pool, a connection or a transaction: Begin on a transaction
// opens a savepoint, as a nested ActiveRecord transaction does.
type conn = DB

// DB is what the sync runs on: a pool, a connection or a transaction. On a
// single connection no query is issued while another's rows are open.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// inTx runs fn in a transaction (a savepoint inside one) and commits it.
func inTx(ctx context.Context, db conn, fn func(tx pgx.Tx) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := fn(tx); err != nil {
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			return errors.Join(err, fmt.Errorf("rollback: %w", rollbackErr))
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Date is a calendar day, as Ruby's Date: midnight UTC.
type Date struct{ time.Time }

func newDate(t time.Time) Date {
	return Date{time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)}
}

func (d Date) String() string       { return d.Format(time.DateOnly) }
func (d Date) addDays(n int) Date   { return Date{d.AddDate(0, 0, n)} }
func (d Date) before(o Date) bool   { return d.Time.Before(o.Time) }
func (d Date) after(o Date) bool    { return d.Time.After(o.Time) }
func (d Date) equal(o Date) bool    { return d.Time.Equal(o.Time) }
func (d Date) daysUntil(o Date) int { return int(o.Sub(d.Time).Hours() / 24) }
func minDate(a, b Date) Date {
	if b.before(a) {
		return b
	}
	return a
}

func maxDate(a, b Date) Date {
	if b.after(a) {
		return b
	}
	return a
}

func datePtr(d Date) *Date { return &d }
func parseISODate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	return Date{t}, err
}

// railsTime is how ActiveRecord writes a timestamp: microseconds, UTC.
func railsTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// iso8601 is TimeWithZone#iso8601 in the zone the sync runs in.
func iso8601(t time.Time, loc *time.Location) string {
	t = t.In(loc)
	if _, offset := t.Zone(); offset == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05-07:00")
}

// decimalText is a numeric column read as text.
func decimalText(text *string) (*decimal.Decimal, error) {
	if text == nil {
		return nil, nil
	}
	d, err := decimal.NewFromString(*text)
	if err != nil {
		return nil, fmt.Errorf("numeric %q: %w", *text, err)
	}
	return &d, nil
}

// decimalArg is a numeric for a query (nil for NULL).
func decimalArg(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.String()
}

func equalDecimals(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// roundScale is ActiveModel's decimal cast for a column with this scale:
// BigDecimal#round, half away from zero.
func roundScale(d decimal.Decimal, scale int32) decimal.Decimal {
	return d.Round(scale)
}

func roundScalePtr(d *decimal.Decimal, scale int32) *decimal.Decimal {
	if d == nil {
		return nil
	}
	r := roundScale(*d, scale)
	return &r
}

// setClause builds "a = $2, b = $3" for an UPDATE of the given columns,
// numbered after offset.
func setClause(columns []string, offset int) string {
	parts := make([]string, len(columns))
	for i, column := range columns {
		parts[i] = fmt.Sprintf("%s = $%d", column, i+offset+1)
	}
	return strings.Join(parts, ", ")
}

// changes are an ActiveRecord update!'s changed attributes, in order.
type changes struct {
	columns []string
	values  []any
}

func (c *changes) set(column string, value any) {
	c.columns = append(c.columns, column)
	c.values = append(c.values, value)
}

func (c *changes) empty() bool { return len(c.columns) == 0 }

// update writes the changes and updated_at, as update! does when something
// changed; nothing otherwise.
func (c *changes) update(ctx context.Context, db conn, table, id string, now time.Time) error {
	if c.empty() {
		return nil
	}
	columns := append(append([]string(nil), c.columns...), "updated_at")
	values := append(append([]any(nil), c.values...), now)
	sql := fmt.Sprintf("UPDATE %s SET %s WHERE id = $1", table, setClause(columns, 1))
	if _, err := db.Exec(ctx, sql, append([]any{id}, values...)...); err != nil {
		return fmt.Errorf("update %s %s: %w", table, id, err)
	}
	return nil
}

// updateColumns is update_columns: no timestamps, no callbacks.
func updateColumns(ctx context.Context, db conn, table, id string, columns []string, values ...any) error {
	sql := fmt.Sprintf("UPDATE %s SET %s WHERE id = $1", table, setClause(columns, 1))
	if _, err := db.Exec(ctx, sql, append([]any{id}, values...)...); err != nil {
		return fmt.Errorf("update %s %s: %w", table, id, err)
	}
	return nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func ptr[T any](v T) *T { return &v }

func equalPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func equalTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// collectStrings reads a one-column result.
func collectStrings(rows pgx.Rows) ([]string, error) {
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("collect rows: %w", err)
	}
	return values, nil
}
