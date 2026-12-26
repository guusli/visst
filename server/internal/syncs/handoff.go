package syncs

import (
	"context"
	"fmt"

	"github.com/guusli/visst/server/internal/exchangerates"
)

// handOffReason is why Rails must run this sync, or "" when Go runs it:
//
//   - a syncable type Go has no syncer for, or an Enable Banking item while
//     no ItemImporter is wired;
//   - a family sync whose children would include such an item (an active
//     Enable Banking item);
//   - a syncable that no longer exists (Rails leaves such a sync syncing
//     after an error in its start callback, which Go does not copy);
//   - a family whose time zone ActiveSupport does not know (Rails writes a
//     debug log entry for it);
//   - an account that needs exchange rates while no exchange rate service
//     is wired (Config.ExchangeRates);
//   - a family sync whose post-sync would generate Brandfetch logos for a
//     website Go cannot read as Ruby's URI does.
//
// A sync that is not pending is never handed off: Sync#perform only skips it.
func (l *lifecycle) handOffReason(ctx context.Context, sync *record) (string, error) {
	if !sync.pending() {
		return "", nil
	}
	switch sync.SyncableType {
	case TypeFamily, TypeAccount:
	case TypeEnableBankingItem:
		if l.config.ItemImporter == nil {
			return "Enable Banking item import is not wired", nil
		}
	default:
		return fmt.Sprintf("no Go syncer for %s", sync.SyncableType), nil
	}
	state, err := l.loadSyncable(ctx, sync)
	if err != nil {
		return "", err
	}
	if !state.exists {
		return "the syncable no longer exists", nil
	}
	if state.familyID != "" {
		family, err := l.family(ctx, state.familyID)
		if err != nil {
			return "", err
		}
		if !l.config.Zones(family.timezone).Known {
			return "the family's time zone is unknown to Rails", nil
		}
	}
	switch sync.SyncableType {
	case TypeFamily:
		return l.familyHandOffReason(ctx, sync.SyncableID)
	case TypeAccount:
		return l.accountHandOffReason(ctx, sync.SyncableID)
	}
	return "", nil
}

func (l *lifecycle) familyHandOffReason(ctx context.Context, familyID string) (string, error) {
	if l.config.ItemImporter == nil {
		var items bool
		err := l.s.db().QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM enable_banking_items WHERE family_id = $1 AND scheduled_for_deletion = false)`,
			familyID).Scan(&items)
		if err != nil {
			return "", fmt.Errorf("enable banking items of family %s: %w", familyID, err)
		}
		if items {
			return "the family has Enable Banking items to import", nil
		}
	}
	unreadable, err := l.unreadableLogoWebsites(ctx, familyID)
	if err != nil {
		return "", err
	}
	if unreadable {
		return "a merchant website Go cannot read for a Brandfetch logo", nil
	}
	return "", nil
}

// accountHandOffReason hands an account that needs exchange rates
// (Account::MarketDataImporter#needs_exchange_rates?) to Rails when Go has
// no exchange rate service.
func (l *lifecycle) accountHandOffReason(ctx context.Context, accountID string) (string, error) {
	if l.config.ExchangeRates != nil {
		return "", nil
	}
	needsRates, err := exchangerates.NeedsExchangeRates(ctx, l.s.db(), accountID)
	if err != nil {
		return "", fmt.Errorf("exchange rate needs of account %s: %w", accountID, err)
	}
	if needsRates {
		return "the account needs exchange rates from the provider", nil
	}
	return "", nil
}
