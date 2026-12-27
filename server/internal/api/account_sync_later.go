package api

import (
	"context"
	"time"

	"github.com/guusli/visst/server/internal/jobs"
	"github.com/guusli/visst/server/internal/store"
)

// accountSyncs runs the account syncs an entry write asks for once it has
// committed (ActiveRecord.after_all_transactions_commit), in the order Rails
// runs them, and enqueues their jobs.
type accountSyncs struct {
	server  *Server
	current *Current
}

// syncFrom is Entry.sync_account_from, in its own transaction.
func (a accountSyncs) syncFrom(ctx context.Context, accountID string, windowStart *Date) error {
	return a.run(ctx, accountID, windowStart, syncAccountFrom)
}

// syncLater is account.sync_later, in its own transaction.
func (a accountSyncs) syncLater(ctx context.Context, accountID string, windowStart *Date) error {
	return a.run(ctx, accountID, windowStart, syncLater)
}

type accountSyncRequest func(ctx context.Context, q *store.Queries, target syncable, windowStart *Date, now time.Time) (string, error)

func (a accountSyncs) run(ctx context.Context, accountID string, windowStart *Date, request accountSyncRequest) error {
	target := accountSyncable(accountID, a.current.Family.ID)
	var syncID string
	err := a.server.inTx(ctx, func(q *store.Queries) error {
		var err error
		syncID, err = request(ctx, q, target, windowStart, time.Now())
		return err
	})
	if err != nil {
		return err
	}
	return a.server.enqueueSyncJobs(ctx, a.current, []string{syncID})
}

// scheduleEntrySync is EntryScheduledSyncJob.schedule_for: an entry dated
// after today in the family's zone syncs its account a few minutes into
// that day.
func (a accountSyncs) scheduleEntrySync(ctx context.Context, entryID, accountID string, date Date) error {
	location := a.current.Location
	if !date.After(today(location).Time) {
		return nil
	}
	runAt := time.Date(date.Year(), date.Month(), date.Day(), 0, 5, 0, 0, location)
	return a.server.enqueue(ctx, a.current, jobs.Job{
		Class: jobs.EntryScheduledSync, Args: jobs.EntryScheduledSyncArgs{EntryID: entryID, AccountID: &accountID}, RunAt: runAt,
	})
}
