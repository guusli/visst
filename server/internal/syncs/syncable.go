package syncs

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Syncable types Go runs.
const (
	TypeFamily            = "Family"
	TypeAccount           = "Account"
	TypeEnableBankingItem = "EnableBankingItem"
)

type familyRow struct {
	id                         string
	timezone                   *string
	currency                   *string
	autoMatchTransfersDisabled bool
}

// syncableState is what the guards of Sync#perform read of the syncable.
type syncableState struct {
	exists               bool
	familyID             string
	scheduledForDeletion bool
}

func (l *lifecycle) loadSyncable(ctx context.Context, r *record) (syncableState, error) {
	var state syncableState
	var familyID *string
	var err error
	switch r.SyncableType {
	case TypeFamily:
		err = l.s.db().QueryRow(ctx, `SELECT id FROM families WHERE id = $1`, r.SyncableID).Scan(&familyID)
	case TypeAccount:
		err = l.s.db().QueryRow(ctx, `SELECT family_id FROM accounts WHERE id = $1`, r.SyncableID).Scan(&familyID)
	case TypeEnableBankingItem:
		err = l.s.db().QueryRow(ctx, `SELECT family_id, scheduled_for_deletion FROM enable_banking_items WHERE id = $1`,
			r.SyncableID).Scan(&familyID, &state.scheduledForDeletion)
	default:
		return state, fmt.Errorf("syncable type %s is not ported", r.SyncableType)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("load %s %s: %w", r.SyncableType, r.SyncableID, err)
	}
	state.exists = true
	if familyID != nil {
		state.familyID = *familyID
	}
	return state, nil
}

// familyOf is Sync#family's id: the syncable's family, "" when the
// syncable is gone.
func (l *lifecycle) familyOf(ctx context.Context, r *record) (string, error) {
	state, err := l.loadSyncable(ctx, r)
	if err != nil {
		return "", err
	}
	return state.familyID, nil
}

func (l *lifecycle) family(ctx context.Context, id string) (familyRow, error) {
	if row, ok := l.families[id]; ok {
		return row, nil
	}
	row := familyRow{id: id}
	err := l.s.db().QueryRow(ctx, `SELECT timezone, currency, auto_match_transfers_disabled FROM families WHERE id = $1`, id).
		Scan(&row.timezone, &row.currency, &row.autoMatchTransfersDisabled)
	if err != nil {
		return row, fmt.Errorf("load family %s: %w", id, err)
	}
	l.families[id] = row
	return row, nil
}

// useFamilyZone is Time.use_zone(family&.resolved_time_zone || Time.zone):
// a blank or unknown family zone keeps the zone the job runs in.
func (l *lifecycle) useFamilyZone(ctx context.Context, familyID string) error {
	if familyID == "" {
		return nil
	}
	family, err := l.family(ctx, familyID)
	if err != nil {
		return err
	}
	if family.timezone == nil || rubyBlank(*family.timezone) {
		return nil
	}
	if zone := l.config.Zones(family.timezone); zone.Known {
		l.zone = zone
	}
	return nil
}
