package api

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/store"
)

// syncVisibleFor is Sync::VISIBLE_FOR.
const syncVisibleFor = 5 * time.Minute

type syncJSON struct {
	Syncing      bool    `json:"syncing"`
	LastSyncedAt *string `json:"last_synced_at"`
}

// getSync serves the family's sync. Rails answers for one account or bank
// connection, and when AutoSync would start a sync first.
func (s *Server) getSync(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Has("account_id") || query.Has("bank_connection_id") {
		s.answerByRails(w, r)
		return
	}
	current := currentFrom(r.Context())
	ctx := r.Context()
	state, err := s.queries.FamilySyncState(ctx, store.FamilySyncStateParams{
		FamilyID:     current.Family.ID,
		VisibleAfter: pgTimestamp(time.Now().Add(-syncVisibleFor)),
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	family, err := s.queries.GetFamilySettings(ctx, current.Family.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	hasActiveAccounts, err := s.queries.FamilyHasActiveAccounts(ctx, current.Family.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if mayAutoSync(hasActiveAccounts, family.AutoSyncOnLogin, state.LastCreatedAt, current.Location, time.Now()) {
		s.answerByRails(w, r)
		return
	}
	writeJSON(w, http.StatusOK, syncJSON{Syncing: state.Syncing, LastSyncedAt: optionalRailsTime(state.LastCompletedAt, current.Location)})
}

// mayAutoSync is AutoSync#family_needs_auto_sync?, except that a family that
// has never synced counts as needing one; Rails decides that case.
func mayAutoSync(hasActiveAccounts, autoSyncOnLogin bool, lastCreatedAt pgtype.Timestamp, location *time.Location, now time.Time) bool {
	if !hasActiveAccounts || !autoSyncOnLogin {
		return false
	}
	if !lastCreatedAt.Valid {
		return true
	}
	return dateIn(lastCreatedAt.Time, location).Before(dateIn(now, location))
}

func dateIn(t time.Time, location *time.Location) time.Time {
	local := t.In(location)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}
