package api

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/railsjobs"
)

// autoCategorizeIDsSQL is the query Family#auto_categorize_entries_later
// plucks with Current.annotatable_entries, as Rails renders it: the ids go
// to the job in the order Postgres returns them, so it stays the same SQL.
//
//go:embed auto_categorize_ids.sql
var autoCategorizeIDsSQL string

var autoCategorizeRefusals = map[string]string{
	"not_configured": "Add an AI key under Settings → Self-hosting first.",
	"turned_off":     "Turn on AI in your preferences first.",
	"no_categories":  "Create some categories first, so AI has something to choose from.",
}

// autoCategorize is UncategorizedTransactionsController#auto_categorize.
func (s *Server) autoCategorize(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := req.current
	refusal, err := s.autoCategorizeRefusal(ctx, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if refusal != "" {
		writeError(w, http.StatusUnprocessableEntity, autoCategorizeRefusals[refusal])
		return
	}
	count, err := s.autoCategorizeEntriesLater(ctx, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, countJSON{Count: count})
}

// UncategorizedTransactionsController#auto_categorize_refusal: the key
// under transactions.ai_categorizations.create, or "".
func (s *Server) autoCategorizeRefusal(ctx context.Context, current *Current) (string, error) {
	configured, err := s.openaiConfigured(ctx)
	if err != nil {
		return "", err
	}
	if !configured {
		return "not_configured", nil
	}
	if !current.User.AiEnabled {
		return "turned_off", nil
	}
	hasCategories, err := s.queries.FamilyHasCategories(ctx, current.Family.ID)
	if err != nil {
		return "", fmt.Errorf("family categories: %w", err)
	}
	if !hasCategories {
		return "no_categories", nil
	}
	return "", nil
}

// Family#auto_categorize_entries_later over the entries the user may
// annotate: AutoCategorizeJob with the ids, when there are any.
func (s *Server) autoCategorizeEntriesLater(ctx context.Context, current *Current) (int, error) {
	rows, err := s.pool.Query(ctx, autoCategorizeIDsSQL, current.Family.ID, current.User.ID)
	if err != nil {
		return 0, fmt.Errorf("auto-categorizable transactions: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("auto-categorizable transactions: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	if err := s.enqueueJob(ctx, current, "AutoCategorizeJob", railsjobs.Record("Family", current.Family.ID), args); err != nil {
		return 0, err
	}
	return len(ids), nil
}
