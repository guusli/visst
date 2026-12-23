package api

import (
	"net/http"
)

type passkeyJSON struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CreatedAt  *string `json:"created_at"`
	LastUsedAt *string `json:"last_used_at"`
}

func (s *Server) listPasskeys(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	rows, err := s.queries.ListPasskeys(r.Context(), current.User.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	passkeys := make([]passkeyJSON, 0, len(rows))
	for _, row := range rows {
		passkeys = append(passkeys, passkeyJSON{
			ID:         row.ID,
			Name:       row.Nickname,
			CreatedAt:  optionalRailsTime(row.CreatedAt, current.Location),
			LastUsedAt: optionalRailsTime(row.LastUsedAt, current.Location),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": passkeys})
}
