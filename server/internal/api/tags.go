package api

import (
	"net/http"
)

type tagJSON struct {
	ID    string  `json:"id"`
	Name  *string `json:"name"`
	Color string  `json:"color"`
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	rows, err := s.queries.ListTags(r.Context(), current.Family.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	tags := make([]tagJSON, 0, len(rows))
	for _, row := range rows {
		tags = append(tags, tagJSON{ID: row.ID, Name: row.Name, Color: row.Color})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}
