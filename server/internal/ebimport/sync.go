// Package ebimport is an Enable Banking connection's sync as Rails runs it
// (EnableBankingItem::Syncer#perform_sync and #perform_post_sync): fetching
// the session, accounts, balances and transactions (EnableBankingItem::Importer),
// storing them on the provider accounts, and importing them into the linked
// accounts (EnableBankingAccount::Processor, EnableBankingEntry::Processor,
// Account::ProviderImportAdapter). The Sync record's lifecycle (starting,
// completing or failing it, locks, children, broadcasts) is the caller's.
package ebimport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/railsjobs"
)

// Options are what the sync needs from the process running it.
type Options struct {
	// Client calls Enable Banking (Provider::EnableBanking::BASE_URL).
	Client *enablebanking.Client
	// Decryptor reads and writes the columns declared `encrypts`.
	Decryptor *railscompat.Decryptor
	// Jobs enqueues the jobs Rails enqueues (SyncJob, CategorizeTransactionsJob).
	Jobs *railsjobs.Client
	// Location is Time.zone during the sync: Sync#perform runs in
	// Family#resolved_time_zone. Nil looks it up.
	Location *time.Location
	// Now is Time.current; nil is time.Now.
	Now func() time.Time
	// ConsentDays is config.x.enable_banking.consent_days; 0 reads
	// ENABLE_BANKING_CONSENT_DAYS as Rails does (default 180).
	ConsentDays int
	// ReuseExplainedAnchor is config.x.balance.reuse_explained_anchor; nil
	// reads BALANCE_REUSE_EXPLAINED_ANCHOR.
	ReuseExplainedAnchor *bool
	// Logger gets what Rails.logger would; nil is slog.Default().
	Logger *slog.Logger
	// SyncJobs enqueues SyncJob for a Sync this sync creates (the account
	// sync set_current_balance schedules): Go's queue or Sidekiq. Nil
	// enqueues it on Sidekiq through Jobs.
	SyncJobs SyncJobEnqueuer
}

// SyncJobEnqueuer is SyncJob.perform_later (syncs.Enqueuer).
type SyncJobEnqueuer interface {
	EnqueueSyncJob(ctx context.Context, syncID, timezone string) error
}

// syncRecord is the Sync row perform_sync gets.
type syncRecord struct {
	ID              string
	SyncableType    string
	SyncableID      string
	ParentID        *string
	CreatedAt       time.Time
	WindowStartDate *Date
	WindowEndDate   *Date
	SyncStats       *string
}

// run is one perform_sync: the item, the provider and the importer's state.
type run struct {
	pool     conn
	opts     Options
	loc      *time.Location
	tzName   string
	log      *slog.Logger
	sync     *syncRecord
	item     *bankItem
	family   family
	provider *enablebanking.Provider

	includePending bool
	// scheduleAccounts is false when the caller schedules the account
	// syncs itself (the Go sync runner).
	scheduleAccounts bool
	// reachedScheduling is true once perform_sync got to
	// schedule_account_syncs (it returns early on a session that needs
	// re-authorization).
	reachedScheduling bool
	importer          *importer
	jobs              []railsjobs.Job
}

// PerformSync is EnableBankingItem::Syncer#perform_sync for the sync with
// this id. The error is what Rails raises (its message becomes sync.error);
// nil when the sync finishes, which includes an expired session, after
// which the connection is flagged requires_update.
func PerformSync(ctx context.Context, pool DB, syncID string, opts Options) error {
	r, err := newRun(ctx, pool, syncID, opts)
	if err != nil {
		return err
	}
	r.scheduleAccounts = true
	return r.performSync(ctx)
}

// PerformPostSync is EnableBankingItem::Syncer#perform_post_sync(sync):
// CategorizeTransactionsJob for the family unless the sync is a family
// sync's child, then a follow-up sync while a full-history request newer
// than the latest sync is open. The caller runs it after the sync's own
// transaction has committed, as Rails' after_all_transactions_commit does.
func PerformPostSync(ctx context.Context, pool DB, syncID string, opts Options) error {
	r, err := newRun(ctx, pool, syncID, opts)
	if err != nil {
		return err
	}
	return r.performPostSync(ctx)
}

func newRun(ctx context.Context, pool conn, syncID string, opts Options) (*run, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.ConsentDays <= 0 {
		opts.ConsentDays = consentDaysFromEnv()
	}
	if opts.ReuseExplainedAnchor == nil {
		value := strings.ToLower(strings.TrimSpace(os.Getenv("BALANCE_REUSE_EXPLAINED_ANCHOR")))
		opts.ReuseExplainedAnchor = ptr(value == "1" || value == "true" || value == "yes")
	}
	if opts.Decryptor == nil {
		return nil, errors.New("ebimport: Options.Decryptor is required")
	}
	r := &run{pool: pool, opts: opts, log: opts.Logger}
	sync, err := loadSync(ctx, pool, syncID)
	if err != nil {
		return nil, err
	}
	if sync.SyncableType != "EnableBankingItem" {
		return nil, fmt.Errorf("ebimport: sync %s is for a %s", syncID, sync.SyncableType)
	}
	r.sync = sync
	if r.item, err = r.loadItem(ctx, pool, sync.SyncableID); err != nil {
		return nil, err
	}
	err = pool.QueryRow(ctx, `SELECT id, timezone, currency FROM families WHERE id = $1`, r.item.FamilyID).
		Scan(&r.family.ID, &r.family.Timezone, &r.family.Currency)
	if err != nil {
		return nil, fmt.Errorf("load family: %w", err)
	}
	r.loc = opts.Location
	if r.loc == nil {
		r.loc = api.FamilyLocation(r.family.Timezone)
	}
	r.tzName = timeZoneName(r.family.Timezone, r.loc)
	if r.includePending, err = syncsIncludePending(ctx, pool); err != nil {
		return nil, err
	}
	return r, nil
}

// timeZoneName is Time.zone.name inside Time.use_zone(resolved_time_zone),
// which Active Job records with each job: the family's zone as stored when
// Rails knows it, else UTC.
func timeZoneName(stored *string, loc *time.Location) string {
	name := deref(stored)
	if name == "" {
		return "UTC"
	}
	if loc != time.UTC {
		return name
	}
	if _, err := time.LoadLocation(name); err == nil {
		return name
	}
	return "UTC"
}

func consentDaysFromEnv() int {
	days, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ENABLE_BANKING_CONSENT_DAYS")))
	if err != nil || days <= 0 {
		return 180
	}
	return days
}

func loadSync(ctx context.Context, db conn, id string) (*syncRecord, error) {
	var s syncRecord
	var start, end *time.Time
	err := db.QueryRow(ctx, `SELECT id, syncable_type, syncable_id, parent_id, created_at, window_start_date, window_end_date, sync_stats
		FROM syncs WHERE id = $1`, id).Scan(&s.ID, &s.SyncableType, &s.SyncableID, &s.ParentID, &s.CreatedAt, &start, &end, &s.SyncStats)
	if err != nil {
		return nil, fmt.Errorf("load sync %s: %w", id, err)
	}
	if start != nil {
		s.WindowStartDate = datePtr(newDate(*start))
	}
	if end != nil {
		s.WindowEndDate = datePtr(newDate(*end))
	}
	return &s, nil
}

// now is Time.current as ActiveRecord stores it.
func (r *run) now() time.Time { return railsTime(r.opts.Now()) }

// today is Date.current in the sync's zone.
func (r *run) today() Date { return newDate(r.opts.Now().In(r.loc)) }

// jobEnqueuer is perform_later: Sidekiq's client, or Go's job router,
// which puts the classes Go runs on its own queue.
type jobEnqueuer interface {
	Enqueue(ctx context.Context, job railsjobs.Job) (railsjobs.Enqueued, error)
}

// enqueue pushes a job as perform_later does once the transaction it was
// called in has committed (callers enqueue after their commit).
func (r *run) enqueue(ctx context.Context, job railsjobs.Job) error {
	if r.opts.Jobs == nil {
		return fmt.Errorf("ebimport: no jobs client to enqueue %s", job.Class)
	}
	if job.Queue == "" {
		queue, ok := railsjobs.QueueFor(job.Class)
		if !ok {
			return fmt.Errorf("ebimport: no queue known for %s", job.Class)
		}
		job.Queue = queue
	}
	if job.Locale == "" {
		job.Locale = "en"
	}
	if job.Timezone == "" {
		job.Timezone = r.tzName
	}
	enqueuer := jobEnqueuer(r.opts.Jobs)
	if router, ok := r.opts.SyncJobs.(jobEnqueuer); ok {
		// With GO_JOBS on: CategorizeTransactionsJob runs in Go.
		enqueuer = router
	}
	if _, err := enqueuer.Enqueue(ctx, job); err != nil {
		return fmt.Errorf("enqueue %s: %w", job.Class, err)
	}
	return nil
}

// performSync is EnableBankingItem::Syncer#perform_sync.
func (r *run) performSync(ctx context.Context) error {
	err := r.performSyncSteps(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		if statsErr := r.collectHealthStats(ctx, []syncErrorStat{{Message: errorMessage(err), Category: "sync_error"}}); statsErr != nil {
			return errors.Join(err, statsErr)
		}
	}
	return err
}

func (r *run) performSyncSteps(ctx context.Context) error {
	r.importer = newImporter(r)
	if err := r.importer.purgeStaleUnlinkedTransactions(ctx); err != nil {
		return err
	}
	if !r.sessionValid() {
		if err := r.setItemStatus(ctx, "requires_update"); err != nil {
			return err
		}
		return r.collectHealthStats(ctx, nil)
	}
	result, err := r.importLatestData(ctx)
	if err != nil {
		return err
	}
	if err := r.collectTruncatedHistoryWarning(ctx, result.TransactionsTruncated); err != nil {
		return err
	}
	if !result.Success {
		if r.item.Status == "requires_update" {
			return r.collectHealthStats(ctx, nil)
		}
		return importFailed(result)
	}
	return r.processImportedAccounts(ctx)
}

// importFailed is the error perform_sync raises for a failed import.
func importFailed(result importResult) error {
	message := result.Error
	if strings.TrimSpace(message) == "" && (result.AccountsFailed > 0 || result.TransactionsFailed > 0) {
		var parts []string
		if result.AccountsFailed > 0 {
			parts = append(parts, fmt.Sprintf("%d %s failed", result.AccountsFailed, pluralize(result.AccountsFailed, "account")))
		}
		if result.TransactionsFailed > 0 {
			parts = append(parts, fmt.Sprintf("%d %s failed", result.TransactionsFailed, pluralize(result.TransactionsFailed, "transaction")))
		}
		message = strings.Join(parts, ", ")
	}
	if strings.TrimSpace(message) == "" {
		message = "Import failed"
	}
	return &SyncError{Message: message}
}

// SyncError is a StandardError perform_sync raises; its message is the
// sync's error.
type SyncError struct{ Message string }

func (e *SyncError) Error() string { return e.Message }

func errorMessage(err error) string {
	var syncErr *SyncError
	if errors.As(err, &syncErr) {
		return syncErr.Message
	}
	var ebErr *enablebanking.Error
	if errors.As(err, &ebErr) {
		return ebErr.Message
	}
	return err.Error()
}

func pluralize(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// processImportedAccounts is perform_sync's phases 2 to 4.
func (r *run) processImportedAccounts(ctx context.Context) error {
	if err := r.collectSetupStats(ctx); err != nil {
		return err
	}
	var unlinked int
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM enable_banking_accounts eba
		LEFT JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
		WHERE eba.enable_banking_item_id = $1 AND ap.id IS NULL AND eba.ignored = false`, r.item.ID).Scan(&unlinked)
	if err != nil {
		return fmt.Errorf("count accounts needing setup: %w", err)
	}
	if err := r.setPendingAccountSetup(ctx, unlinked > 0); err != nil {
		return err
	}
	linkedAccountIDs, err := r.linkedVisibleAccountIDs(ctx)
	if err != nil {
		return err
	}
	if len(linkedAccountIDs) > 0 {
		if err := r.processAccounts(ctx); err != nil {
			return err
		}
		if err := r.collectTransactionStats(ctx, linkedAccountIDs); err != nil {
			return err
		}
		r.reachedScheduling = true
		if r.scheduleAccounts {
			if err := r.scheduleAccountSyncs(ctx); err != nil {
				return err
			}
		}
	}
	return r.collectHealthStats(ctx, nil)
}

func (r *run) linkedVisibleAccountIDs(ctx context.Context) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT accounts.id FROM enable_banking_accounts eba
		INNER JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
		INNER JOIN accounts ON accounts.id = ap.account_id
		WHERE eba.enable_banking_item_id = $1 AND accounts.status IN ('draft', 'active')`, r.item.ID)
	if err != nil {
		return nil, fmt.Errorf("linked accounts: %w", err)
	}
	return collectStrings(rows)
}

// sessionValid is EnableBankingItem#session_valid?.
func (r *run) sessionValid() bool {
	return present(deref(r.item.SessionID)) &&
		(r.item.SessionExpiresAt == nil || r.item.SessionExpiresAt.After(r.opts.Now()))
}

// setItemStatus is update!(status:) on the item.
func (r *run) setItemStatus(ctx context.Context, status string) error {
	if r.item.Status == status {
		return nil
	}
	c := changes{}
	c.set("status", status)
	if err := c.update(ctx, r.pool, "enable_banking_items", r.item.ID, r.now()); err != nil {
		return err
	}
	r.item.Status = status
	return nil
}

func (r *run) setPendingAccountSetup(ctx context.Context, pending bool) error {
	var current *bool
	if err := r.pool.QueryRow(ctx, `SELECT pending_account_setup FROM enable_banking_items WHERE id = $1`, r.item.ID).Scan(&current); err != nil {
		return fmt.Errorf("read pending_account_setup: %w", err)
	}
	if current != nil && *current == pending {
		return nil
	}
	c := changes{}
	c.set("pending_account_setup", pending)
	return c.update(ctx, r.pool, "enable_banking_items", r.item.ID, r.now())
}

// importLatestData is EnableBankingItem#import_latest_enable_banking_data.
func (r *run) importLatestData(ctx context.Context) (importResult, error) {
	provider, err := r.enableBankingProvider()
	if err != nil {
		return importResult{}, err
	}
	if provider == nil {
		return importResult{}, &SyncError{Message: "Enable Banking provider is not configured"}
	}
	r.provider = provider
	if !r.sessionValid() {
		if err := r.setItemStatus(ctx, "requires_update"); err != nil {
			return importResult{}, err
		}
		return importResult{}, &SyncError{Message: "Enable Banking session is not valid or has expired"}
	}
	return r.importer.importData(ctx)
}

// ErrUnreadableKey is a connection key Go does not read as OpenSSL does; the
// sync is left to Rails.
var ErrUnreadableKey = enablebanking.ErrUnreadableKey

// enableBankingProvider is EnableBankingItem#enable_banking_provider: nil
// without credentials.
func (r *run) enableBankingProvider() (*enablebanking.Provider, error) {
	if !present(deref(r.item.ApplicationID)) || !present(deref(r.item.ClientCertificate)) || !present(deref(r.item.CountryCode)) {
		return nil, nil
	}
	if r.opts.Client == nil {
		return nil, errors.New("ebimport: Options.Client is required")
	}
	key, err := enablebanking.ParsePrivateKey(*r.item.ClientCertificate)
	if err != nil {
		return nil, fmt.Errorf("enable banking item %s: %w", r.item.ID, err)
	}
	return r.opts.Client.Provider(*r.item.ApplicationID, key), nil
}

// psuHeaders is build_psu_headers.
func (r *run) psuHeaders() []enablebanking.PSUHeader {
	required, _ := r.item.AspspRequiredPSUHeaders.([]any)
	if len(required) == 0 {
		return nil
	}
	for _, header := range required {
		if strings.ToLower(rubyToS(header)) != "psu-ip-address" {
			return nil
		}
	}
	ip := deref(r.item.LastPSUIP)
	if !publicAddress(ip) {
		return nil
	}
	return []enablebanking.PSUHeader{{"Psu-Ip-Address", ip}}
}

// syncsIncludePending is Setting.syncs_include_pending (default true).
func syncsIncludePending(ctx context.Context, db conn) (bool, error) {
	var value *string
	err := db.QueryRow(ctx, `SELECT value FROM settings WHERE var = 'syncs_include_pending' LIMIT 1`).Scan(&value)
	if err != nil && !isNoRows(err) {
		return false, fmt.Errorf("setting syncs_include_pending: %w", err)
	}
	if value == nil || strings.TrimSpace(*value) == "" {
		return true, nil
	}
	var decoded any
	if err := yaml.Unmarshal([]byte(*value), &decoded); err != nil {
		return false, fmt.Errorf("setting syncs_include_pending: %w", err)
	}
	switch v := decoded.(type) {
	case nil:
		return true, nil
	case bool:
		return v, nil
	case string:
		return v == "true" || v == "1", nil
	case int:
		return v == 1, nil
	}
	return false, nil
}

// enqueueSyncJob is SyncJob.perform_later(sync).
func (r *run) enqueueSyncJob(ctx context.Context, syncID string) error {
	if r.opts.SyncJobs != nil {
		return r.opts.SyncJobs.EnqueueSyncJob(ctx, syncID, r.tzName)
	}
	return r.enqueue(ctx, railsjobs.Job{Class: "SyncJob", Args: []any{railsjobs.Record("Sync", syncID)}})
}
