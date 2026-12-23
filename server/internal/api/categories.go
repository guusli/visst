package api

import (
	"net/http"
)

func (s *Server) listCategories(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	family, err := s.queries.GetFamilySettings(r.Context(), current.Family.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	rows, err := s.queries.ListCategoriesByHierarchy(r.Context(), current.Family.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	categories := make([]categoryJSON, 0, len(rows))
	for _, row := range rows {
		categories = append(categories, categoryJSON{ID: row.ID, Name: row.Name, Color: row.Color, ParentID: row.ParentID, Icon: row.LucideIcon})
	}
	writeJSON(w, http.StatusOK, map[string]any{"locked": family.CategoriesLocked, "categories": categories})
}
