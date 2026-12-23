package railsjobs

// queues are the queue_as of the app's jobs (app/jobs); a job without its
// own inherits ApplicationJob's low_priority. queues_test.go checks this
// against the Ruby source.
var queues = map[string]string{
	"AccountLogoBackfillJob":            "scheduled",
	"AccountLogoFetchJob":               "low_priority",
	"AutoCategorizeJob":                 "low_priority",
	"AutoMatchTransfersJob":             "medium_priority",
	"CategorizeTransactionsJob":         "medium_priority",
	"DataCacheClearJob":                 "low_priority",
	"DataCleanerJob":                    "scheduled",
	"DebugLogCleanupJob":                "scheduled",
	"DestroyJob":                        "low_priority",
	"EntryScheduledSyncJob":             "low_priority",
	"ExchangeRateBalanceRefreshJob":     "low_priority",
	"ImportMarketDataJob":               "scheduled",
	"SessionCleanerJob":                 "scheduled",
	"SyncAllJob":                        "scheduled",
	"SyncCleanerJob":                    "scheduled",
	"SyncJob":                           "high_priority",
	"SyncScheduledItemsJob":             "scheduled",
	"Transaction::DiscardAttachmentJob": "low_priority",
	"UserPurgeJob":                      "low_priority",
}

// QueueFor is the queue Rails puts a job class on.
func QueueFor(class string) (string, bool) {
	queue, ok := queues[class]
	return queue, ok
}
