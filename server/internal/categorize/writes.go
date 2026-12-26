package categorize

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// writer writes as the family's job: Time.current in its zone.
type writer struct {
	familyID string
	location *time.Location
	now      func() time.Time
}

func (w *writer) stamp() pgtype.Timestamp {
	return pgtype.Timestamp{Time: w.now().UTC().Truncate(time.Microsecond), Valid: true}
}

// inTransaction runs work in one database transaction (with_lock,
// ActiveRecord::Base.transaction).
func (w *writer) inTransaction(ctx context.Context, db DB, work func(tx DB) (bool, error)) (bool, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	result, err := work(tx)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return result, nil
}

// enrich is Enrichable#enrich_attribute for merchant_id or category_id: the
// save (with Transaction's after_save callbacks and the entry's touch) and
// the provenance. It reports whether the value changed.
func (w *writer) enrich(ctx context.Context, db DB, t *transaction, attr, value, source string, metadata []member) (bool, error) {
	if t.lockedAttr(attr) {
		return false, nil
	}
	current := t.categoryID
	if attr == "merchant_id" {
		current = t.merchantID
	}
	if current != nil && *current == value {
		return false, nil
	}
	now := w.stamp()
	if _, err := db.Exec(ctx, `UPDATE transactions SET `+attr+` = $2, updated_at = $3 WHERE id = $1`, t.id, value, now); err != nil {
		return false, fmt.Errorf("save transaction %s: %w", t.id, err)
	}
	if err := touchEntry(ctx, db, t, now); err != nil {
		return false, err
	}
	if attr == "merchant_id" {
		t.merchantID = &value
		if _, err := db.Exec(ctx, `DELETE FROM family_merchant_associations fma WHERE fma.family_id = $1 AND fma.merchant_id = $2
			AND EXISTS (SELECT 1 FROM merchants m WHERE m.id = $2 AND m.type = 'ProviderMerchant')`, w.familyID, value); err != nil {
			return false, fmt.Errorf("clear merchant association: %w", err)
		}
	} else {
		t.categoryID = &value
		if _, err := db.Exec(ctx, `UPDATE data_enrichments SET metadata = COALESCE(metadata, '{}'::jsonb) || '{"superseded": true}'::jsonb
			WHERE enrichable_type = 'Transaction' AND enrichable_id = $1 AND attribute_name = 'category_id' AND source IN ('ai', 'bayes')`, t.id); err != nil {
			return false, fmt.Errorf("supersede category claims of %s: %w", t.id, err)
		}
	}
	if err := w.logEnrichment(ctx, db, t.id, attr, value, source, metadata); err != nil {
		return false, err
	}
	return true, nil
}

func touchEntry(ctx context.Context, db DB, t *transaction, now pgtype.Timestamp) error {
	if _, err := db.Exec(ctx, `UPDATE entries SET updated_at = $2 WHERE id = $1`, t.entry.id, now); err != nil {
		return fmt.Errorf("touch entry of %s: %w", t.id, err)
	}
	return nil
}

// logEnrichment is Enrichable#log_enrichment: DataEnrichment.find_or_create_by,
// then value and metadata saved when they changed.
func (w *writer) logEnrichment(ctx context.Context, db DB, transactionID, attr, value, source string, metadata []member) error {
	var id string
	err := db.QueryRow(ctx, `SELECT id::text FROM data_enrichments WHERE enrichable_type = 'Transaction' AND enrichable_id = $1
		AND attribute_name = $2 AND source = $3 LIMIT 1`, transactionID, attr, source).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		now := w.stamp()
		err = db.QueryRow(ctx, `INSERT INTO data_enrichments (enrichable_type, enrichable_id, attribute_name, source, created_at, updated_at)
			VALUES ('Transaction', $1, $2, $3, $4, $4) RETURNING id::text`, transactionID, attr, source, now).Scan(&id)
	}
	if err != nil {
		return fmt.Errorf("data enrichment of %s: %w", transactionID, err)
	}
	valueJSON := string(asJSON(value))
	metadataJSON := string(asJSON(metadata))
	if metadata == nil {
		metadataJSON = "{}"
	}
	_, err = db.Exec(ctx, `UPDATE data_enrichments SET
		value = CASE WHEN value IS NOT NULL AND value = $2::jsonb THEN value ELSE $2::jsonb END,
		metadata = CASE WHEN metadata IS NOT NULL AND metadata = $3::jsonb THEN metadata ELSE $3::jsonb END,
		updated_at = $4
		WHERE id = $1 AND (value IS NULL OR value <> $2::jsonb OR metadata IS NULL OR metadata <> $3::jsonb)`,
		id, valueJSON, metadataJSON, w.stamp())
	if err != nil {
		return fmt.Errorf("save data enrichment %s: %w", id, err)
	}
	return nil
}

// lockAttr is Enrichable#lock_attr!: the attribute locked at Time.current.
func (w *writer) lockAttr(ctx context.Context, db DB, t *transaction, attr string) error {
	stamp := railsTime(w.now(), w.location)
	t.locked = t.locked.set(attr, stamp)
	now := w.stamp()
	_, err := db.Exec(ctx, `UPDATE transactions SET locked_attributes = COALESCE(locked_attributes, '{}'::jsonb) || jsonb_build_object($2::text, $3::text),
		updated_at = $4 WHERE id = $1`, t.id, attr, stamp, now)
	if err != nil {
		return fmt.Errorf("lock %s of %s: %w", attr, t.id, err)
	}
	return touchEntry(ctx, db, t, now)
}

// railsTime is a time as ActiveSupport renders it in JSON: in the zone,
// with milliseconds, and Z only for UTC itself.
func railsTime(t time.Time, location *time.Location) string {
	local := t.In(location)
	stamp := local.Format("2006-01-02T15:04:05.000")
	if name, _ := local.Zone(); name == "UTC" || name == "UCT" {
		return stamp + "Z"
	}
	return stamp + local.Format("-07:00")
}

// debugLog is DebugLogEntry.capture(category: "auto_categorization", ...):
// a failure to write it is not the job's.
func (w *writer) debugLog(ctx context.Context, db DB, level, message, source string, metadata []member) error {
	now := w.stamp()
	_, err := db.Exec(ctx, `INSERT INTO debug_log_entries
		(category, level, message, source, metadata, family_id, account_id, user_id, account_provider_id, provider_key, created_at, updated_at)
		VALUES ('auto_categorization', $1, $2, $3, $4::jsonb, $5, NULL, NULL, NULL, NULL, $6, $6)`,
		level, message, source, string(asJSON(metadata)), w.familyID, now)
	if err != nil {
		slog.Error("DebugLogEntry.capture failed", "err", err)
	}
	return nil
}
