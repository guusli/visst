package api

import (
	"context"
	"net/http"
	"time"

	"github.com/guusli/visst/server/internal/store"
)

const merchantUnlinkGrace = 30

// listMerchants is Family#available_merchants_for: the family's own
// merchants, those on transactions the user can see, and those unlinked in
// the last 30 days, which are also listed as removed.
func (s *Server) listMerchants(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	ctx := r.Context()
	ids, err := s.merchantIDs(ctx, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	rows, err := s.queries.ListMerchantsByID(ctx, ids.available())
	if err != nil {
		internalError(w, r, err)
		return
	}
	brandfetch, err := s.loadBrandfetch(ctx)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newMerchantsJSON(rows, ids.manageable(), brandfetch))
}

type merchantIDSets struct {
	assigned, recentlyUnlinked, own []string
}

func (s *Server) merchantIDs(ctx context.Context, current *Current) (merchantIDSets, error) {
	assigned, err := s.queries.AssignedMerchantIDs(ctx, store.AssignedMerchantIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		return merchantIDSets{}, err
	}
	since := time.Now().In(current.Location).AddDate(0, 0, -merchantUnlinkGrace)
	unlinked, err := s.queries.RecentlyUnlinkedMerchantIDs(ctx, store.RecentlyUnlinkedMerchantIDsParams{FamilyID: current.Family.ID, Since: pgTimestamp(since)})
	if err != nil {
		return merchantIDSets{}, err
	}
	own, err := s.queries.FamilyMerchantIDs(ctx, &current.Family.ID)
	if err != nil {
		return merchantIDSets{}, err
	}
	return merchantIDSets{assigned: assigned, recentlyUnlinked: unlinked, own: own}, nil
}

func (m merchantIDSets) available() []string {
	return uniqueStrings(m.assigned, m.recentlyUnlinked, m.own)
}

func (m merchantIDSets) manageable() map[string]bool {
	ids := map[string]bool{}
	for _, id := range uniqueStrings(m.own, m.assigned) {
		ids[id] = true
	}
	return ids
}

func uniqueStrings(lists ...[]string) []string {
	seen := map[string]bool{}
	unique := []string{}
	for _, list := range lists {
		for _, value := range list {
			if !seen[value] {
				seen[value] = true
				unique = append(unique, value)
			}
		}
	}
	return unique
}

func newMerchantsJSON(rows []store.ListMerchantsByIDRow, manageable map[string]bool, brandfetch brandfetchSettings) map[string]any {
	merchants := make([]merchantJSON, 0, len(rows))
	removed := []string{}
	for _, row := range rows {
		merchants = append(merchants, merchantJSON{
			ID:           row.ID,
			Name:         row.Name,
			LogoURL:      brandfetch.transform(presence(row.LogoUrl)),
			Own:          row.Type == "FamilyMerchant",
			Color:        row.Color,
			WebsiteURL:   presence(row.WebsiteUrl),
			UploadedLogo: row.UploadedLogo,
		})
		if !manageable[row.ID] {
			removed = append(removed, row.ID)
		}
	}
	return map[string]any{"merchants": merchants, "removed_ids": removed}
}
