package syncs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

const (
	// SyncJob::LONG_WAIT_THRESHOLD and LONG_WAIT_REPORT_EVERY.
	longWaitThreshold   = time.Hour
	longWaitReportEvery = int(longWaitThreshold / (30 * time.Second))
)

type debugLogEntry struct {
	level    string
	message  string
	source   string
	familyID string
	metadata []metadataField
}

type metadataField struct {
	key   string
	value any
}

// captureDebugLog is DebugLogEntry.capture(category: "sync", ...): a failure
// to write it is logged, not raised.
func (l *lifecycle) captureDebugLog(ctx context.Context, entry debugLogEntry) {
	if err := l.writeDebugLog(ctx, entry); err != nil {
		slog.Error("DebugLogEntry.capture failed", "err", err)
	}
}

func (l *lifecycle) writeDebugLog(ctx context.Context, entry debugLogEntry) error {
	metadata, err := orderedJSON(entry.metadata)
	if err != nil {
		return err
	}
	var familyID any
	if entry.familyID != "" {
		familyID = entry.familyID
	}
	now := ts(l.s.now())
	_, err = l.s.db().Exec(ctx, `INSERT INTO debug_log_entries
		(category, level, message, source, metadata, family_id, account_id, user_id, account_provider_id, provider_key, created_at, updated_at)
		VALUES ('sync', $1, $2, $3, $4::jsonb, $5, NULL, NULL, NULL, NULL, $6, $6)`,
		entry.level, entry.message, entry.source, metadata, familyID, now)
	if err != nil {
		return fmt.Errorf("insert debug log entry: %w", err)
	}
	return nil
}

func orderedJSON(fields []metadataField) (string, error) {
	out := []byte{'{'}
	for i, field := range fields {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := json.Marshal(field.key)
		if err != nil {
			return "", err
		}
		value, err := json.Marshal(field.value)
		if err != nil {
			return "", err
		}
		out = append(append(append(out, key...), ':'), value...)
	}
	return string(append(out, '}')), nil
}

func syncMetadata(sync *record, extra ...metadataField) []metadataField {
	return append([]metadataField{
		{"sync_id", sync.ID}, {"syncable_type", sync.SyncableType}, {"syncable_id", sync.SyncableID},
	}, extra...)
}

// reportLostExecutionLock is Sync#report_lost_execution_lock.
func (l *lifecycle) reportLostExecutionLock(ctx context.Context, sync *record) {
	familyID, err := l.familyOf(ctx, sync)
	if err != nil {
		slog.Error("family for lost lock report", "sync", sync.ID, "err", err)
	}
	l.captureDebugLog(ctx, debugLogEntry{
		level: "warn",
		message: fmt.Sprintf("Sync %s no longer held the sync lock of %s#%s when it finished; "+
			"another sync of it may have run at the same time", sync.ID, sync.SyncableType, sync.SyncableID),
		source:   "Sync",
		familyID: familyID,
		metadata: syncMetadata(sync),
	})
}

// reportLongWait is SyncJob#report_long_wait: once the sync has waited an
// hour for the lock, a warning every 120 attempts.
func (l *lifecycle) reportLongWait(ctx context.Context, sync *record, executions int) error {
	waitingFor := l.s.clock().Sub(sync.CreatedAt)
	if waitingFor <= longWaitThreshold || executions%longWaitReportEvery != 0 {
		return nil
	}
	familyID, err := l.familyOf(ctx, sync)
	if err != nil {
		return err
	}
	l.captureDebugLog(ctx, debugLogEntry{
		level: "warn",
		message: fmt.Sprintf("Sync %s has waited %dh for another sync of %s#%s to finish",
			sync.ID, int(waitingFor/time.Hour), sync.SyncableType, sync.SyncableID),
		source:   "SyncJob",
		familyID: familyID,
		metadata: syncMetadata(sync, metadataField{"attempts", executions}),
	})
	return nil
}
