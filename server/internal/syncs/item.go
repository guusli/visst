package syncs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/railsjobs"
)

// Window is a sync's window_start_date and window_end_date (invalid for
// none).
type Window struct {
	Start pgtype.Date
	End   pgtype.Date
}

// ItemImporter imports an Enable Banking item for the sync with this id
// (whose sync_stats it records): everything
// EnableBankingItem::Syncer#perform_sync does before it schedules the
// account syncs (stale payload purge, the session check and requires_update,
// the import, sync_stats, pending_account_setup, process_accounts). db is
// the sync's connection or transaction; an error fails the sync with its
// message (implement RubyMessage() for Rails' text). scheduleAccountSyncs
// says whether perform_sync got as far as schedule_account_syncs (it returns
// early when the session needs re-authorization); if so the runner syncs the
// linked visible accounts as children. The runner runs the item's post-sync.
//
// Until one is wired (Config.ItemImporter), syncs that need an item import
// are handed to Rails.
type ItemImporter interface {
	Import(ctx context.Context, db DB, syncID, itemID string, window Window) (scheduleAccountSyncs bool, err error)
}

// performItemSync is EnableBankingItem::Syncer#perform_sync with the import
// delegated to the ItemImporter, then schedule_account_syncs for the
// linked, visible accounts when there are any.
func (l *lifecycle) performItemSync(ctx context.Context, sync *record) error {
	window := Window{Start: sync.WindowStart, End: sync.WindowEnd}
	scheduleAccountSyncs, err := l.config.ItemImporter.Import(ctx, l.s.db(), sync.ID, sync.SyncableID, window)
	if err != nil || !scheduleAccountSyncs {
		return err
	}
	linked, err := l.ids(ctx, `
		SELECT accounts.id FROM enable_banking_accounts
		JOIN account_providers ON account_providers.provider_type = 'EnableBankingAccount' AND account_providers.provider_id = enable_banking_accounts.id
		JOIN accounts ON accounts.id = account_providers.account_id
		WHERE enable_banking_accounts.enable_banking_item_id = $1 AND accounts.status IN ('draft', 'active')`, sync.SyncableID)
	if err != nil {
		return fmt.Errorf("linked accounts of item %s: %w", sync.SyncableID, err)
	}
	if len(linked) == 0 {
		return nil
	}
	accounts, err := l.ids(ctx, `
		SELECT accounts.id FROM accounts
		JOIN account_providers ON account_providers.account_id = accounts.id
		JOIN enable_banking_accounts ON account_providers.provider_type = 'EnableBankingAccount' AND enable_banking_accounts.id = account_providers.provider_id
		WHERE enable_banking_accounts.enable_banking_item_id = $1 AND accounts.status IN ('draft', 'active')`, sync.SyncableID)
	if err != nil {
		return fmt.Errorf("accounts of item %s: %w", sync.SyncableID, err)
	}
	parentID := sync.ID
	for _, accountID := range accounts {
		request := syncRequest{ParentID: &parentID, WindowStart: sync.WindowStart, WindowEnd: sync.WindowEnd}
		if _, err := l.syncLater(ctx, target{Type: TypeAccount, ID: accountID}, request); err != nil {
			return err
		}
	}
	return nil
}

// itemPostSync is EnableBankingItem::Syncer#perform_post_sync: categorizing
// unless a family sync does it once all its banks are in, then, after the
// transaction, one more sync while a recent full-history request is open.
func (l *lifecycle) itemPostSync(ctx context.Context, sync *record) error {
	var familyID string
	if err := l.s.db().QueryRow(ctx, `SELECT family_id FROM enable_banking_items WHERE id = $1`, sync.SyncableID).Scan(&familyID); err != nil {
		return fmt.Errorf("family of item %s: %w", sync.SyncableID, err)
	}
	if sync.ParentID == nil {
		if err := l.enqueueRailsJob(ctx, "CategorizeTransactionsJob", time.Time{}, railsjobs.Record("Family", familyID)); err != nil {
			return err
		}
	}
	return l.s.afterCommitOnce(ctx, "late-full-history:"+sync.ID, func(ctx context.Context) error {
		return l.queueSyncForLateFullHistoryRequest(ctx, sync.SyncableID)
	})
}

// fullHistoryRequestWindow is EnableBankingItem::Importer::FULL_HISTORY_REQUEST_WINDOW.
const fullHistoryRequestWindow = time.Hour

func (l *lifecycle) queueSyncForLateFullHistoryRequest(ctx context.Context, itemID string) error {
	var requestedAt pgtype.Timestamp
	err := l.s.db().QueryRow(ctx, `SELECT full_history_fetch_requested_at FROM enable_banking_items WHERE id = $1 LIMIT 1`, itemID).Scan(&requestedAt)
	if err != nil {
		return fmt.Errorf("full history request of item %s: %w", itemID, err)
	}
	if !requestedAt.Valid || !requestedAt.Time.After(l.s.now().Add(-fullHistoryRequestWindow)) {
		return nil
	}
	var latest pgtype.Timestamp
	err = l.s.db().QueryRow(ctx, `SELECT created_at FROM syncs WHERE syncable_type = 'EnableBankingItem' AND syncable_id = $1
		ORDER BY created_at DESC, id DESC LIMIT 1`, itemID).Scan(&latest)
	if err != nil && !isNoRows(err) {
		return fmt.Errorf("latest sync of item %s: %w", itemID, err)
	}
	if latest.Valid && !requestedAt.Time.After(latest.Time) {
		return nil
	}
	_, err = l.syncLater(ctx, target{Type: TypeEnableBankingItem, ID: itemID}, syncRequest{})
	return err
}
