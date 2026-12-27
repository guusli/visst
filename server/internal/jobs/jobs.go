// Package jobs names the server's background jobs and their arguments, for
// the code that asks for one. internal/jobqueue runs them.
package jobs

import (
	"context"
	"time"
)

const (
	Sync                 = "SyncJob"
	EntryScheduledSync   = "EntryScheduledSyncJob"
	CategorizeNew        = "CategorizeTransactionsJob"
	AutoCategorize       = "AutoCategorizeJob"
	AutoMatchTransfers   = "AutoMatchTransfersJob"
	ClearDataCache       = "DataCacheClearJob"
	ImportMarketData     = "ImportMarketDataJob"
	RefreshRatedBalances = "ExchangeRateBalanceRefreshJob"
	SyncAll              = "SyncAllJob"
	SyncScheduledItems   = "SyncScheduledItemsJob"
	CleanSyncs           = "SyncCleanerJob"
	CleanData            = "DataCleanerJob"
	CleanDebugLog        = "DebugLogCleanupJob"
	CleanSessions        = "SessionCleanerJob"
	defaultPriority      = "low_priority"
	scheduledPriority    = "scheduled"
	highPriority         = "high_priority"
	mediumPriority       = "medium_priority"
)

// queues are the queues of the classes that are not on low_priority.
var queues = map[string]string{
	Sync:               highPriority,
	CategorizeNew:      mediumPriority,
	AutoMatchTransfers: mediumPriority,
	ImportMarketData:   scheduledPriority,
	SyncAll:            scheduledPriority,
	SyncScheduledItems: scheduledPriority,
	CleanSyncs:         scheduledPriority,
	CleanData:          scheduledPriority,
	CleanDebugLog:      scheduledPriority,
	CleanSessions:      scheduledPriority,
}

// QueueFor is the queue of a class, which decides what runs first.
func QueueFor(class string) string {
	if queue, ok := queues[class]; ok {
		return queue
	}
	return defaultPriority
}

// Job is one job to run. Args are stored as JSON; nil is none.
type Job struct {
	Class string
	Args  any
	// Timezone is the zone the job runs in; UTC when empty.
	Timezone string
	// RunAt is when it runs; now when zero.
	RunAt time.Time
}

// Enqueuer puts jobs on the queue. A job that depends on a transaction is
// enqueued after its commit.
type Enqueuer interface {
	Enqueue(ctx context.Context, job Job) error
}

type SyncArgs struct {
	SyncID string `json:"sync_id"`
}

type EntryScheduledSyncArgs struct {
	EntryID   string  `json:"entry_id"`
	AccountID *string `json:"account_id"`
}

// FamilyArgs are the arguments of every job that takes a family.
type FamilyArgs struct {
	FamilyID string `json:"family_id"`
}

type AutoCategorizeArgs struct {
	FamilyID       string   `json:"family_id"`
	TransactionIDs []string `json:"transaction_ids"`
}

type ImportMarketDataArgs struct {
	Mode       string `json:"mode"`
	ClearCache bool   `json:"clear_cache"`
}
