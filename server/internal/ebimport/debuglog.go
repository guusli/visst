package ebimport

import (
	"context"
)

// debugLog is one DebugLogEntry.capture call. FamilyID, AccountID and
// AccountProviderID are the records (or ids) passed; the rest are resolved
// as log! resolves them.
type debugLog struct {
	Category          string
	Level             string
	Message           string
	Source            string
	FamilyID          *string
	AccountID         *string
	AccountProviderID *string
	Metadata          *Object
}

// captureDebugLog is DebugLogEntry.capture with provider_key
// "enable_banking": it never fails the sync; a failed insert is logged.
func (r *run) captureDebugLog(ctx context.Context, db conn, entry debugLog) {
	if err := r.insertDebugLog(ctx, db, entry); err != nil {
		r.log.Error("DebugLogEntry.capture failed", "error", err)
	}
}

func (r *run) insertDebugLog(ctx context.Context, db conn, entry debugLog) error {
	accountID := entry.AccountID
	if accountID == nil && entry.AccountProviderID != nil {
		var resolved *string
		err := db.QueryRow(ctx, `SELECT account_id FROM account_providers WHERE id = $1`, *entry.AccountProviderID).Scan(&resolved)
		if err != nil && !isNoRows(err) {
			return err
		}
		accountID = resolved
	}
	familyID := entry.FamilyID
	if familyID == nil && accountID != nil {
		var resolved *string
		err := db.QueryRow(ctx, `SELECT family_id FROM accounts WHERE id = $1`, *accountID).Scan(&resolved)
		if err != nil && !isNoRows(err) {
			return err
		}
		familyID = resolved
	}
	metadata := entry.Metadata
	if metadata == nil {
		metadata = NewObject()
	}
	now := r.now()
	_, err := db.Exec(ctx, `INSERT INTO debug_log_entries
		(category, level, message, source, metadata, family_id, account_id, account_provider_id, provider_key, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'enable_banking', $9, $9)`,
		entry.Category, entry.Level, entry.Message, entry.Source, jsonArg(metadata),
		familyID, accountID, entry.AccountProviderID, now)
	return err
}
