package ebimport

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The SyncStats::Collector methods EnableBankingItem::Syncer uses. Each one
// merges its stats into syncs.sync_stats (JSON text) with update!, whose
// after_commit touches the family's latest_sync_activity_at.

type syncErrorStat struct {
	Message  string
	Category string
}

// collectHealthStats is collect_health_stats(sync, errors:).
func (r *run) collectHealthStats(ctx context.Context, errs []syncErrorStat) error {
	stats := NewObject().Set("import_started", true)
	if len(errs) > 0 {
		list := make([]any, len(errs))
		for i, e := range errs {
			list[i] = NewObject().Set("message", e.Message).Set("category", e.Category)
		}
		stats.Set("errors", list)
		stats.Set("total_errors", intNumber(len(errs)))
	} else {
		stats.Set("total_errors", intNumber(0))
	}
	return r.mergeSyncStats(ctx, stats)
}

// collectSetupStats is collect_setup_stats over the item's provider
// accounts: linked ones have an account, ignored ones need no setup.
func (r *run) collectSetupStats(ctx context.Context) error {
	var total, linked, ignored int
	err := r.pool.QueryRow(ctx, `SELECT count(*), count(a.id), count(*) FILTER (WHERE eba.ignored)
		FROM enable_banking_accounts eba
		LEFT JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
		LEFT JOIN accounts a ON a.id = ap.account_id
		WHERE eba.enable_banking_item_id = $1`, r.item.ID).Scan(&total, &linked, &ignored)
	if err != nil {
		return fmt.Errorf("setup stats: %w", err)
	}
	stats := NewObject().
		Set("total_accounts", intNumber(total)).
		Set("linked_accounts", intNumber(linked)).
		Set("unlinked_accounts", intNumber(total-linked-ignored))
	return r.mergeSyncStats(ctx, stats)
}

// collectTransactionStats is collect_transaction_stats(sync, account_ids:,
// source: "enable_banking"), over the sync's lifetime so far.
func (r *run) collectTransactionStats(ctx context.Context, accountIDs []string) error {
	start := r.sync.CreatedAt
	end := r.opts.Now()
	var imported, updated int
	err := r.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE created_at BETWEEN $2 AND $3),
			count(*) FILTER (WHERE updated_at BETWEEN $2 AND $3 AND NOT (created_at BETWEEN $2 AND $3))
		FROM entries
		WHERE account_id = ANY($1) AND source = 'enable_banking' AND entryable_type = 'Transaction'`,
		accountIDs, start, railsTime(end)).Scan(&imported, &updated)
	if err != nil {
		return fmt.Errorf("transaction stats: %w", err)
	}
	stats := NewObject().
		Set("tx_imported", intNumber(imported)).
		Set("tx_updated", intNumber(updated)).
		Set("tx_seen", intNumber(imported+updated)).
		Set("window_start", iso8601(start, r.loc)).
		Set("window_end", iso8601(end, r.loc))
	return r.mergeSyncStats(ctx, stats)
}

// collectTruncatedHistoryWarning is the syncer's
// collect_truncated_history_warning: a data quality warning for each
// account whose full history could not be fetched.
func (r *run) collectTruncatedHistoryWarning(ctx context.Context, count int) error {
	if count <= 0 {
		return nil
	}
	format := "Enable Banking: the full transaction history of %d accounts could not be fetched, so older transactions may be missing"
	if count == 1 {
		format = "Enable Banking: the full transaction history of %d account could not be fetched, so older transactions may be missing"
	}
	detail := NewObject().Set("message", fmt.Sprintf(format, count)).Set("severity", "warning")
	stats := NewObject().
		Set("data_warnings", intNumber(count)).
		Set("notices", intNumber(0)).
		Set("data_quality_details", []any{detail})
	return r.mergeSyncStats(ctx, stats)
}

// mergeSyncStats is merge_sync_stats: the stats merged into the stored
// ones, written only when that changes them. Rails logs a failure and
// carries on.
func (r *run) mergeSyncStats(ctx context.Context, stats *Object) error {
	var stored *string
	if err := r.pool.QueryRow(ctx, `SELECT sync_stats FROM syncs WHERE id = $1`, r.sync.ID).Scan(&stored); err != nil {
		r.log.Warn("SyncStats::Collector#merge_sync_stats failed", "error", err)
		return nil
	}
	existing := NewObject()
	if stored != nil && strings.TrimSpace(*stored) != "" {
		parsed, err := parseJSON([]byte(*stored))
		if err != nil {
			r.log.Warn("SyncStats::Collector#merge_sync_stats failed", "error", err)
			return nil
		}
		if object, ok := parsed.(*Object); ok {
			existing = object
		}
	}
	merged := existing.Merge(stats)
	text := encodeJSON(merged, false)
	if stored != nil && rubyEqual(existing, merged) && *stored == text {
		return nil
	}
	return inTx(ctx, r.pool, func(tx pgx.Tx) error {
		now := r.now()
		if _, err := tx.Exec(ctx, `UPDATE syncs SET sync_stats = $2, updated_at = $3 WHERE id = $1`, r.sync.ID, text, now); err != nil {
			return fmt.Errorf("merge sync stats: %w", err)
		}
		return touchFamilySyncActivity(ctx, tx, r.item.FamilyID, now)
	})
}

// touchFamilySyncActivity is Sync's after_commit update_family_sync_timestamp.
func touchFamilySyncActivity(ctx context.Context, db conn, familyID string, now time.Time) error {
	if _, err := db.Exec(ctx, `UPDATE families SET latest_sync_activity_at = $2, updated_at = $2 WHERE id = $1`, familyID, now); err != nil {
		return fmt.Errorf("touch family sync activity: %w", err)
	}
	return nil
}

func intNumber(n int) Number { return Number{Text: fmt.Sprint(n)} }
