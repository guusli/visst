package api

import (
	"fmt"
	"net/http"

	"github.com/guusli/visst/server/internal/store"
)

type sharingMemberJSON struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Permission *string `json:"permission"`
}

// getAccountSharing is AccountSharingsController#show: who else in the
// family sees the account, which only its owner may ask.
func (s *Server) getAccountSharing(w http.ResponseWriter, r *http.Request) {
	id, ok := accountID(r, "account_id")
	if !ok && s.passToRails(w, r) {
		return
	}
	current := currentFrom(r.Context())
	account, found, err := s.accessibleAccountOwner(r.Context(), current, id)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if account.OwnerID == nil || *account.OwnerID != current.User.ID {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	rows, err := s.queries.ListSharingMembers(r.Context(), store.ListSharingMembersParams{
		AccountID: account.ID, FamilyID: current.Family.ID, OwnerID: account.OwnerID,
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	members := make([]sharingMemberJSON, 0, len(rows))
	for _, row := range rows {
		name, err := s.memberName(row)
		if err != nil {
			internalError(w, r, err)
			return
		}
		members = append(members, sharingMemberJSON{ID: row.ID, Name: name, Permission: row.Permission})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (s *Server) memberName(row store.ListSharingMembersRow) (string, error) {
	first, err := s.decryptOptional(row.FirstName)
	if err != nil {
		return "", fmt.Errorf("user %s: %w", row.ID, err)
	}
	last, err := s.decryptOptional(row.LastName)
	if err != nil {
		return "", fmt.Errorf("user %s: %w", row.ID, err)
	}
	email, err := s.decryptOptional(row.Email)
	if err != nil {
		return "", fmt.Errorf("user %s: %w", row.ID, err)
	}
	return displayName(first, last, email), nil
}
