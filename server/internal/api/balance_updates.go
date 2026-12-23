package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

type balanceUpdateJSON struct {
	ID       string  `json:"id"`
	Date     *Date   `json:"date"`
	Amount   string  `json:"amount"`
	Currency *string `json:"currency"`
	Notes    string  `json:"notes"`
	Opening  bool    `json:"opening"`
}

// accessibleAccountOwner finds an account the user may see, including one
// being deleted, as Current.user.accessible_accounts.find does.
func (s *Server) accessibleAccountOwner(ctx context.Context, current *Current, id string) (store.GetAccessibleAccountOwnerRow, bool, error) {
	if !uuidPattern.MatchString(id) {
		return store.GetAccessibleAccountOwnerRow{}, false, nil
	}
	row, err := s.queries.GetAccessibleAccountOwner(ctx, store.GetAccessibleAccountOwnerParams{
		AccountID: id, FamilyID: current.Family.ID, UserID: &current.User.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, fmt.Errorf("load account: %w", err)
	}
	return row, true, nil
}

func (s *Server) listBalanceUpdates(w http.ResponseWriter, r *http.Request) {
	id, ok := accountID(r, "account_id")
	if !ok && s.passToRails(w, r) {
		return
	}
	current := currentFrom(r.Context())
	ctx := r.Context()
	account, found, err := s.accessibleAccountOwner(ctx, current, id)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	page, perPage, err := pagingParams(r)
	var invalid paramError
	if errors.As(err, &invalid) {
		writeError(w, http.StatusUnprocessableEntity, invalid.Error())
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}

	count, err := s.queries.CountBalanceUpdates(ctx, account.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	totalPages := max(1, int((count+int64(perPage)-1)/int64(perPage)))
	page = min(page, totalPages)
	rows, err := s.queries.ListBalanceUpdates(ctx, store.ListBalanceUpdatesParams{
		AccountID: account.ID, PageLimit: int32(perPage), PageOffset: int32((page - 1) * perPage),
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	updates := make([]balanceUpdateJSON, 0, len(rows))
	for _, row := range rows {
		update, err := newBalanceUpdateJSON(row)
		if err != nil {
			internalError(w, r, err)
			return
		}
		updates = append(updates, update)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"balance_updates": updates,
		"pagination":      paginationJSON{Page: page, PerPage: perPage, TotalPages: totalPages, TotalCount: count},
	})
}

// pagingParams are the page and per_page of BaseController, in the order
// Rails reads them.
func pagingParams(r *http.Request) (page, perPage int, err error) {
	query := r.URL.Query()
	if page, err = rubyPositiveIntParam(query, "page", 1); err != nil {
		return 0, 0, err
	}
	if perPage, err = rubyPositiveIntParam(query, "per_page", 50); err != nil {
		return 0, 0, err
	}
	if !slices.Contains(perPageOptions, perPage) {
		return 0, 0, invalidParam("per_page")
	}
	return page, perPage, nil
}

func newBalanceUpdateJSON(row store.ListBalanceUpdatesRow) (balanceUpdateJSON, error) {
	amount, err := rubyMoney(row.Amount)
	if err != nil {
		return balanceUpdateJSON{}, err
	}
	return balanceUpdateJSON{
		ID:       row.ID,
		Date:     optionalDate(row.Date),
		Amount:   amount,
		Currency: row.Currency,
		Notes:    deref(row.Notes),
		Opening:  row.Kind == "opening_anchor",
	}, nil
}
