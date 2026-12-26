package syncs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/debuglog"
	"github.com/guusli/visst/server/internal/railsjobs"
)

const (
	// Sync::STALE_AFTER, HUNG_LOCK_IDLE_AFTER and HUNG_LOCK_RETRY_FOR.
	staleAfter        = 24 * time.Hour
	hungLockIdleAfter = time.Hour
	hungLockRetryFor  = 24 * time.Hour
	// DataCacheClearJob::SYNC_RETRY_WAIT.
	dataCacheClearRetryWait = time.Minute
)

// ErrRecordNotFound is a job whose record argument is gone: Active Job's
// DeserializationError, which ApplicationJob discards.
var ErrRecordNotFound = errors.New("record not found")

// lifecycleIn is a run in the job's zone (Time.zone inside the job).
func (r *Runner) lifecycleIn(conn DB, timezone string) *lifecycle {
	l := r.newLifecycle(conn)
	if timezone != "" {
		l.zone = r.config.Zones(&timezone)
	}
	return l
}

// SyncAll is SyncAllJob#perform: every family's sync_later, in id order;
// a failing family is logged and skipped.
func (r *Runner) SyncAll(ctx context.Context, conn DB, timezone string) error {
	l := r.lifecycleIn(conn, timezone)
	families, err := l.ids(ctx, `SELECT id FROM families ORDER BY id`)
	if err != nil {
		return fmt.Errorf("families to sync: %w", err)
	}
	for _, id := range families {
		if _, err := l.syncLater(ctx, target{Type: TypeFamily, ID: id}, syncRequest{}); err != nil {
			slog.Error("Failed to sync family", "family", id, "err", err)
		}
	}
	return nil
}

// AutoMatchTransfers is AutoMatchTransfersJob#perform:
// family.auto_match_transfers!.
func (r *Runner) AutoMatchTransfers(ctx context.Context, conn DB, familyID, timezone string) error {
	l := r.lifecycleIn(conn, timezone)
	if err := l.requireFamily(ctx, familyID); err != nil {
		return err
	}
	return l.autoMatchTransfers(ctx, familyID, nil, pgtype.Date{})
}

func (l *lifecycle) requireFamily(ctx context.Context, familyID string) error {
	var id string
	err := l.s.db().QueryRow(ctx, `SELECT id FROM families WHERE id = $1`, familyID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("family %s: %w", familyID, ErrRecordNotFound)
	}
	if err != nil {
		return fmt.Errorf("load family %s: %w", familyID, err)
	}
	return nil
}

// ClearDataCache is DataCacheClearJob#perform: wait for a running sync,
// refresh market data, then under the family and account locks delete the
// family's balances and sync it. Refreshing market data calls the exchange
// rate provider, which Go does not: a family whose accounts need rates is
// handed to Rails (*HandOff) before anything is written.
func (r *Runner) ClearDataCache(ctx context.Context, conn DB, familyID, timezone string) error {
	l := r.lifecycleIn(conn, timezone)
	if err := l.requireFamily(ctx, familyID); err != nil {
		return err
	}
	running, err := l.familySyncRunning(ctx, familyID)
	if err != nil || running {
		return errors.Join(err, l.retryDataCacheClear(ctx, familyID))
	}
	if reason, err := l.familyNeedsExchangeRates(ctx, familyID); err != nil || reason != "" {
		return errors.Join(err, handOffIf(reason))
	}
	return l.s.transaction(ctx, func() error {
		if err := l.lockFamilyAndAccounts(ctx, familyID); err != nil {
			return err
		}
		running, err := l.familySyncRunning(ctx, familyID)
		if err != nil || running {
			return errors.Join(err, l.retryDataCacheClear(ctx, familyID))
		}
		if _, err := l.s.db().Exec(ctx, `DELETE FROM balances WHERE account_id IN (SELECT id FROM accounts WHERE family_id = $1)`, familyID); err != nil {
			return fmt.Errorf("delete balances of family %s: %w", familyID, err)
		}
		_, err = l.syncLater(ctx, target{Type: TypeFamily, ID: familyID}, syncRequest{})
		return err
	})
}

func handOffIf(reason string) error {
	if reason == "" {
		return nil
	}
	return &HandOff{Reason: reason}
}

// familySyncRunning is DataCacheClearJob#sync_running?: a visible sync of
// the family or one of its accounts.
func (l *lifecycle) familySyncRunning(ctx context.Context, familyID string) (bool, error) {
	var running bool
	err := l.s.db().QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM syncs
		WHERE status IN ('pending', 'syncing') AND created_at > $2 AND cancel_requested_at IS NULL
		  AND ((syncable_type = 'Family' AND syncable_id = $1)
		    OR (syncable_type = 'Account' AND syncable_id IN (SELECT id FROM accounts WHERE family_id = $1))))`,
		familyID, ts(l.s.now().Add(-visibleFor))).Scan(&running)
	if err != nil {
		return false, fmt.Errorf("running syncs of family %s: %w", familyID, err)
	}
	return running, nil
}

// familyNeedsExchangeRates says why Family::MarketDataRefresher would ask
// the provider: an account with entries in another currency, or in a
// currency other than the family's.
func (l *lifecycle) familyNeedsExchangeRates(ctx context.Context, familyID string) (string, error) {
	accounts, err := l.ids(ctx, `SELECT id FROM accounts WHERE family_id = $1 ORDER BY id`, familyID)
	if err != nil {
		return "", fmt.Errorf("accounts of family %s: %w", familyID, err)
	}
	for _, id := range accounts {
		reason, err := l.accountHandOffReason(ctx, id)
		if err != nil || reason != "" {
			return reason, err
		}
	}
	return "", nil
}

func (l *lifecycle) lockFamilyAndAccounts(ctx context.Context, familyID string) error {
	if _, err := l.s.db().Exec(ctx, `SELECT id FROM families WHERE id = $1 LIMIT 1 FOR UPDATE`, familyID); err != nil {
		return fmt.Errorf("lock family %s: %w", familyID, err)
	}
	if _, err := l.s.db().Exec(ctx, `SELECT id FROM accounts WHERE family_id = $1 ORDER BY id FOR UPDATE`, familyID); err != nil {
		return fmt.Errorf("lock accounts of family %s: %w", familyID, err)
	}
	return nil
}

// retryDataCacheClear is DataCacheClearJob.set(wait: 1.minute).perform_later(family).
func (l *lifecycle) retryDataCacheClear(ctx context.Context, familyID string) error {
	return l.enqueueRailsJob(ctx, "DataCacheClearJob", l.s.clock().Add(dataCacheClearRetryWait), railsjobs.Record("Family", familyID))
}

// CleanSyncs is SyncCleanerJob#perform (Sync.clean): the hung execution
// locks of recently staled syncs are released, then every sync incomplete
// for a day is marked stale (releasing its lock if it had started). A
// failure is logged, as the job's sweep rescues it.
func (r *Runner) CleanSyncs(ctx context.Context, conn DB, timezone string) error {
	l := r.lifecycleIn(conn, timezone)
	if err := l.cleanSyncs(ctx); err != nil {
		slog.Error("SyncCleanerJob sweep syncs failed", "err", err)
	}
	return nil
}

func (l *lifecycle) cleanSyncs(ctx context.Context) error {
	now := l.s.now()
	stale, err := l.loadRecords(ctx, `SELECT DISTINCT ON (syncable_type, syncable_id) `+recordColumns+` FROM syncs
		WHERE status = 'stale' AND syncing_at IS NOT NULL AND created_at > $1
		  AND NOT EXISTS (
		    SELECT 1 FROM syncs running
		    WHERE running.status = 'syncing'
		      AND running.syncable_type = syncs.syncable_type AND running.syncable_id = syncs.syncable_id)
		ORDER BY syncable_type, syncable_id, created_at DESC`, ts(now.Add(-(staleAfter + hungLockRetryFor))))
	if err != nil {
		return err
	}
	for _, sync := range stale {
		l.releaseHungExecutionLock(ctx, sync)
	}
	incomplete, err := l.loadRecords(ctx, `SELECT `+recordColumns+` FROM syncs
		WHERE status IN ('pending', 'syncing') AND created_at < $1 ORDER BY id`, ts(now.Add(-staleAfter)))
	if err != nil {
		return err
	}
	for _, sync := range incomplete {
		wasSyncing := sync.syncing()
		if err := l.markStale(ctx, sync); err != nil {
			return err
		}
		if wasSyncing {
			l.releaseHungExecutionLock(ctx, sync)
		}
	}
	return nil
}

func (l *lifecycle) loadRecords(ctx context.Context, sql string, args ...any) ([]*record, error) {
	rows, err := l.s.db().Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("load syncs: %w", err)
	}
	defer rows.Close()
	var records []*record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}

// markStale is mark_stale! on a loaded sync: saved in its own
// transaction, then the event's and the record's after_commit.
func (l *lifecycle) markStale(ctx context.Context, sync *record) error {
	return l.s.transaction(ctx, func() error {
		if err := l.transition(ctx, sync, StatusStale); err != nil {
			return err
		}
		return l.afterTransition(ctx, sync, StatusStale)
	})
}

// releaseHungExecutionLock is Sync#release_hung_execution_lock: the
// session holding the syncable's lock is terminated if it has been idle
// for an hour, checked and signalled in one statement; each one ended, or
// a failure, is written to the debug log.
func (l *lifecycle) releaseHungExecutionLock(ctx context.Context, sync *record) {
	key := ExecutionLockKey(sync.SyncableType, sync.SyncableID)
	rows, err := l.s.db().Query(ctx, `SELECT l.pid, pg_terminate_backend(l.pid) FROM pg_locks l
		JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE l.locktype = 'advisory' AND l.granted
		  AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
		  AND l.classid = $1 AND l.objid = $2 AND l.objsubid = 1
		  AND l.pid <> pg_backend_pid()
		  AND a.state IN ('idle', 'idle in transaction', 'idle in transaction (aborted)')
		  AND a.state_change < $3`,
		uint32(key>>32), uint32(key&0xFFFFFFFF), l.s.now().Add(-hungLockIdleAfter))
	if err != nil {
		l.reportHungLockRelease(ctx, sync, nil, false, err)
		return
	}
	type ended struct {
		pid        int32
		terminated bool
	}
	var found []ended
	for rows.Next() {
		var e ended
		if err := rows.Scan(&e.pid, &e.terminated); err != nil {
			rows.Close()
			l.reportHungLockRelease(ctx, sync, nil, false, err)
			return
		}
		found = append(found, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		l.reportHungLockRelease(ctx, sync, nil, false, err)
		return
	}
	for _, e := range found {
		pid := e.pid
		l.reportHungLockRelease(ctx, sync, &pid, e.terminated, nil)
	}
}

// reportHungLockRelease is Sync#report_hung_lock_release.
func (l *lifecycle) reportHungLockRelease(ctx context.Context, sync *record, pid *int32, terminated bool, failure error) {
	level := "error"
	var message string
	if terminated {
		level = "warn"
		message = fmt.Sprintf("Ended hung session %d holding the sync lock of %s#%s for stale sync %s", *pid, sync.SyncableType, sync.SyncableID, sync.ID)
	} else {
		reason := "pg_terminate_backend returned false"
		if failure != nil {
			reason = failure.Error()
		}
		message = fmt.Sprintf("Could not end the hung session holding the sync lock of %s#%s for stale sync %s: %s", sync.SyncableType, sync.SyncableID, sync.ID, reason)
	}
	familyID, err := l.familyOf(ctx, sync)
	if err != nil {
		slog.Error("family for hung lock report", "sync", sync.ID, "err", err)
	}
	var pidValue any
	if pid != nil {
		pidValue = *pid
	}
	l.captureDebugLog(ctx, debugLogEntry{
		level: level, message: message, source: "Sync", familyID: familyID,
		metadata: syncMetadata(sync, metadataField{"pid", pidValue}),
	})
}

// SyncScheduledItems is SyncScheduledItemsJob#perform: each due schedule
// is advanced to its next boundary, then its connection syncs; a schedule
// whose connection type is gone, or whose connection is, is removed. A
// failure is written to the debug log and the next schedule goes on.
func (r *Runner) SyncScheduledItems(ctx context.Context, conn DB, timezone string) error {
	l := r.lifecycleIn(conn, timezone)
	due, err := l.dueSchedules(ctx)
	if err != nil {
		return err
	}
	for _, schedule := range due {
		familyID, err := l.runSchedule(ctx, schedule)
		if err != nil {
			l.captureScheduleFailure(ctx, schedule, familyID, err)
		}
	}
	return nil
}

type syncSchedule struct {
	id           string
	syncableType string
	syncableID   string
}

// schedulableTypes is SyncSchedule.schedulable_associations: the Syncable
// models of Family's *_items associations.
var schedulableTypes = map[string]string{TypeEnableBankingItem: "enable_banking_items"}

func (l *lifecycle) dueSchedules(ctx context.Context) ([]syncSchedule, error) {
	rows, err := l.s.db().Query(ctx, `SELECT id, syncable_type, syncable_id FROM sync_schedules WHERE next_run_at <= $1 ORDER BY id`, ts(l.s.now()))
	if err != nil {
		return nil, fmt.Errorf("due sync schedules: %w", err)
	}
	defer rows.Close()
	var due []syncSchedule
	for rows.Next() {
		var s syncSchedule
		if err := rows.Scan(&s.id, &s.syncableType, &s.syncableID); err != nil {
			return nil, err
		}
		due = append(due, s)
	}
	return due, rows.Err()
}

// runSchedule is one iteration of the job; it returns the connection's
// family, for the failure report.
func (l *lifecycle) runSchedule(ctx context.Context, schedule syncSchedule) (string, error) {
	table, ok := schedulableTypes[schedule.syncableType]
	if !ok {
		return "", l.destroySchedule(ctx, schedule.id)
	}
	advanced, err := l.advanceSchedule(ctx, schedule.id)
	if err != nil || !advanced {
		return "", err
	}
	var familyID string
	var scheduledForDeletion bool
	err = l.s.db().QueryRow(ctx, `SELECT family_id, scheduled_for_deletion FROM `+table+` WHERE id = $1`, schedule.syncableID).
		Scan(&familyID, &scheduledForDeletion)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", l.destroySchedule(ctx, schedule.id)
	}
	if err != nil {
		return "", fmt.Errorf("load %s %s: %w", schedule.syncableType, schedule.syncableID, err)
	}
	if scheduledForDeletion {
		return familyID, nil
	}
	_, err = l.syncLater(ctx, target{Type: schedule.syncableType, ID: schedule.syncableID}, syncRequest{})
	return familyID, err
}

func (l *lifecycle) destroySchedule(ctx context.Context, id string) error {
	if _, err := l.s.db().Exec(ctx, `DELETE FROM sync_schedules WHERE id = $1`, id); err != nil {
		return fmt.Errorf("destroy sync schedule %s: %w", id, err)
	}
	return nil
}

// advanceSchedule is SyncSchedule#advance!: under the row lock, a schedule
// still due moves to the first multiple of its interval (from the epoch)
// after now. False when it is no longer due or gone.
func (l *lifecycle) advanceSchedule(ctx context.Context, id string) (bool, error) {
	from := l.s.now()
	advanced := false
	err := l.s.transaction(ctx, func() error {
		var nextRunAt time.Time
		var interval int
		err := l.s.db().QueryRow(ctx, `SELECT next_run_at, interval_minutes FROM sync_schedules WHERE id = $1 LIMIT 1 FOR UPDATE`, id).
			Scan(&nextRunAt, &interval)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock sync schedule %s: %w", id, err)
		}
		if nextRunAt.After(from) {
			return nil
		}
		if !validInterval(interval) {
			return &recordInvalid{message: "Validation failed: Interval minutes is not included in the list"}
		}
		next := nextBoundaryAfter(from, interval)
		if _, err := l.s.db().Exec(ctx, `UPDATE sync_schedules SET next_run_at = $2, updated_at = $3 WHERE id = $1`, id, ts(next), ts(l.s.now())); err != nil {
			return fmt.Errorf("advance sync schedule %s: %w", id, err)
		}
		advanced = true
		return nil
	})
	return advanced, err
}

// SyncSchedule::INTERVALS.
var scheduleIntervals = []int{15, 30, 60, 120, 240, 360, 720}

func validInterval(minutes int) bool {
	for _, m := range scheduleIntervals {
		if m == minutes {
			return true
		}
	}
	return false
}

func nextBoundaryAfter(t time.Time, intervalMinutes int) time.Time {
	seconds := int64(intervalMinutes) * 60
	return time.Unix((t.Unix()/seconds+1)*seconds, 0).UTC()
}

// captureScheduleFailure is SyncScheduledItemsJob#capture_failure.
func (l *lifecycle) captureScheduleFailure(ctx context.Context, schedule syncSchedule, familyID string, failure error) {
	slog.Error("[SyncScheduledItemsJob] Failed to sync", "syncable", schedule.syncableType+" "+schedule.syncableID, "err", failure)
	providerKey := underscore(strings.TrimSuffix(schedule.syncableType, "Item"))
	err := debuglog.Write(ctx, l.s.db(), debuglog.Entry{
		Category: "provider_sync", Level: "error", Message: "Scheduled sync could not be started",
		Source: "SyncScheduledItemsJob", FamilyID: familyID, ProviderKey: providerKey,
		Metadata: []debuglog.Field{
			{Key: "syncable_type", Value: schedule.syncableType}, {Key: "syncable_id", Value: schedule.syncableID},
			{Key: "error_class", Value: errorClassName(failure)},
		},
	}, l.s.now())
	if err != nil {
		slog.Error("DebugLogEntry.capture failed", "err", err)
	}
}

func errorClassName(err error) string {
	var named interface{ RubyClass() string }
	if errors.As(err, &named) {
		return named.RubyClass()
	}
	return "StandardError"
}

// underscore is ActiveSupport's String#underscore for a constant name.
func underscore(name string) string {
	var out strings.Builder
	for i, r := range name {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				out.WriteByte('_')
			}
			out.WriteRune(r + ('a' - 'A'))
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}
