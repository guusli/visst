// Package debuglog writes debug_log_entries rows as DebugLogEntry.capture
// writes them (the /settings/debug log).
package debuglog

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Field is one metadata key, in the order Ruby's hash has it.
type Field struct {
	Key   string
	Value any
}

// Entry is DebugLogEntry.capture's arguments. Empty ids are NULL.
type Entry struct {
	Category    string
	Level       string
	Message     string
	Source      string
	FamilyID    string
	ProviderKey string
	Metadata    []Field
}

type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Write inserts the entry, created and updated at now.
func Write(ctx context.Context, db DB, entry Entry, now time.Time) error {
	metadata, err := OrderedJSON(entry.Metadata)
	if err != nil {
		return err
	}
	stamp := pgtype.Timestamp{Time: now.UTC().Truncate(time.Microsecond), Valid: true}
	_, err = db.Exec(ctx, `INSERT INTO debug_log_entries
		(category, level, message, source, metadata, family_id, account_id, user_id, account_provider_id, provider_key, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, NULL, NULL, NULL, $7, $8, $8)`,
		entry.Category, entry.Level, entry.Message, entry.Source, metadata, nullIfEmpty(entry.FamilyID), nullIfEmpty(entry.ProviderKey), stamp)
	if err != nil {
		return fmt.Errorf("insert debug log entry: %w", err)
	}
	return nil
}

// OrderedJSON is a JSON object with the fields in order.
func OrderedJSON(fields []Field) (string, error) {
	out := []byte{'{'}
	for i, field := range fields {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := json.Marshal(field.Key)
		if err != nil {
			return "", err
		}
		value, err := json.Marshal(field.Value)
		if err != nil {
			return "", err
		}
		out = append(append(append(out, key...), ':'), value...)
	}
	return string(append(out, '}')), nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
