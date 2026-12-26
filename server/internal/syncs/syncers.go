package syncs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

// RubyMessage is the message Rails would record for err (e.message): the
// Ruby message of a failure Go reproduces, else Go's own text.
func RubyMessage(err error) string {
	var ruby interface{ RubyMessage() string }
	if errors.As(err, &ruby) {
		return ruby.RubyMessage()
	}
	return err.Error()
}

// performAccountSync is Account::Syncer#perform_sync: the account's
// exchange rates (import_market_data), then its balances, which fetch a
// rate still missing from the provider as Money#exchange_to does. Without
// the exchange rate service an account that needs rates is handed to Rails.
func (l *lifecycle) performAccountSync(ctx context.Context, sync *record) error {
	rates := l.rates()
	if rates != nil {
		l.importAccountMarketData(ctx, rates, sync.SyncableID)
	}
	opts := balance.Options{Today: balance.DateIn(l.s.clock(), l.zone.Location), Now: l.s.clock, FetchRate: l.fetchRate(rates)}
	if sync.WindowStart.Valid {
		start := balance.DateIn(sync.WindowStart.Time, time.UTC)
		opts.WindowStartDate = &start
	}
	return l.s.transaction(ctx, func() error {
		_, err := balance.Materialize(ctx, store.New(l.s.db()), sync.SyncableID, opts)
		return err
	})
}

// accountPostSync is Account::Syncer#perform_post_sync: transfer matching
// for the account from the sync's window start.
func (l *lifecycle) accountPostSync(ctx context.Context, sync *record) error {
	var familyID string
	if err := l.s.db().QueryRow(ctx, `SELECT family_id FROM accounts WHERE id = $1`, sync.SyncableID).Scan(&familyID); err != nil {
		return fmt.Errorf("family of account %s: %w", sync.SyncableID, err)
	}
	accountID := sync.SyncableID
	return l.autoMatchTransfers(ctx, familyID, &accountID, sync.WindowStart)
}

// performFamilySync is Family::Syncer#perform_sync: a child sync for every
// syncable item and manual account, stopping once cancellation is
// requested.
func (l *lifecycle) performFamilySync(ctx context.Context, sync *record) error {
	children, err := l.familyChildSyncables(ctx, sync.SyncableID)
	if err != nil {
		return err
	}
	parentID := sync.ID
	for _, child := range children {
		var cancelRequested pgtype.Timestamp
		if err := l.s.db().QueryRow(ctx, `SELECT cancel_requested_at FROM syncs WHERE id = $1 LIMIT 1`, sync.ID).Scan(&cancelRequested); err != nil {
			return fmt.Errorf("read cancellation of sync %s: %w", sync.ID, err)
		}
		if cancelRequested.Valid {
			break
		}
		_, err := l.syncLater(ctx, child, syncRequest{ParentID: &parentID, WindowStart: sync.WindowStart, WindowEnd: sync.WindowEnd})
		if err != nil {
			return err
		}
	}
	return nil
}

// familyChildSyncables is Family::Syncer#child_syncables: the active
// Enable Banking items, then family.accounts.manual, in the order Postgres
// returns them for Rails' queries.
func (l *lifecycle) familyChildSyncables(ctx context.Context, familyID string) ([]target, error) {
	var children []target
	items, err := l.ids(ctx, `SELECT "enable_banking_items".id FROM "enable_banking_items" WHERE "enable_banking_items"."family_id" = $1 AND "enable_banking_items"."scheduled_for_deletion" = FALSE`, familyID)
	if err != nil {
		return nil, fmt.Errorf("enable banking items of family %s: %w", familyID, err)
	}
	for _, id := range items {
		children = append(children, target{Type: TypeEnableBankingItem, ID: id})
	}
	accounts, err := l.ids(ctx, `SELECT "accounts".id FROM "accounts" LEFT OUTER JOIN "account_providers" ON "account_providers"."account_id" = "accounts"."id" WHERE "accounts"."family_id" = $1 AND "account_providers"."id" IS NULL`, familyID)
	if err != nil {
		return nil, fmt.Errorf("manual accounts of family %s: %w", familyID, err)
	}
	for _, id := range accounts {
		children = append(children, target{Type: TypeAccount, ID: id})
	}
	return children, nil
}

// familyPostSync is Family::Syncer#perform_post_sync.
func (l *lifecycle) familyPostSync(ctx context.Context, familyID string) error {
	if err := l.autoMatchTransfers(ctx, familyID, nil, pgtype.Date{}); err != nil {
		return err
	}
	l.backfillProviderMerchantLogos(ctx, familyID)
	return l.enqueueRailsJob(ctx, "CategorizeTransactionsJob", time.Time{}, railsjobs.Record("Family", familyID))
}

// enqueueRailsJob is perform_later of a job Rails' worker runs, in the
// zone the run is in, once the transaction commits.
func (l *lifecycle) enqueueRailsJob(ctx context.Context, class string, runAt time.Time, args ...any) error {
	queue, ok := railsjobs.QueueFor(class)
	if !ok {
		return fmt.Errorf("no queue known for %s", class)
	}
	job := railsjobs.Job{Class: class, Queue: queue, Args: args, Timezone: l.zone.Name, RunAt: runAt}
	return l.s.afterCommitOnce(ctx, "", func(ctx context.Context) error {
		if _, err := l.config.RailsJobs.Enqueue(ctx, job); err != nil {
			return fmt.Errorf("enqueue %s: %w", class, err)
		}
		return nil
	})
}

func (l *lifecycle) ids(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := l.s.db().Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
