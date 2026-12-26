package ebimport

import (
	"context"
	"fmt"

	"github.com/guusli/visst/server/internal/syncs"
)

// ItemImporter is syncs.ItemImporter: EnableBankingItem::Syncer#perform_sync
// up to schedule_account_syncs, which the runner does, as is
// perform_post_sync.
type ItemImporter struct {
	Options Options
}

var _ syncs.ItemImporter = (*ItemImporter)(nil)

// Import runs the import for the sync on db (the sync's connection).
// It reports whether perform_sync reached schedule_account_syncs.
func (im *ItemImporter) Import(ctx context.Context, db syncs.DB, syncID, itemID string, _ syncs.Window) (bool, error) {
	r, err := newRun(ctx, db, syncID, im.Options)
	if err != nil {
		return false, err
	}
	if r.item.ID != itemID {
		return false, fmt.Errorf("ebimport: sync %s is for item %s, not %s", syncID, r.item.ID, itemID)
	}
	if err := r.performSync(ctx); err != nil {
		return false, &rubyError{err: err}
	}
	return r.reachedScheduling, nil
}

// rubyError carries the message Rails records for the error.
type rubyError struct{ err error }

func (e *rubyError) Error() string       { return e.err.Error() }
func (e *rubyError) Unwrap() error       { return e.err }
func (e *rubyError) RubyMessage() string { return errorMessage(e.err) }
