package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

const (
	msgSyncedAccount  = "This account gets its balance from the bank."
	msgUnlinkFirst    = "Unlink the account from its bank before deleting it."
	msgNumberTooLarge = "That number is too large."
	msgOwnerFamily    = "Owner must belong to the same family as the account"
)

// AccountsController::TEXT_FIELDS, in the order Rails reads them.
var accountTextFields = []string{"name", "subtype", "institution_name", "institution_domain", "notes"}

// accountChanges is AccountsController#requested_changes.
type accountChanges struct {
	text               map[string]*string
	active             *bool
	excludeFromReports *bool
	balance            *decimal.Decimal
	hasAvailableCredit bool
	availableCredit    *decimal.Decimal
}

func (c accountChanges) any() bool {
	return len(c.text) > 0 || c.active != nil || c.excludeFromReports != nil || c.balance != nil || c.hasAvailableCredit
}

func (c accountChanges) textValue(field string) (*string, bool) {
	value, ok := c.text[field]
	return value, ok
}

func requestedAccountChanges(params jsonParams, accountableType string) (accountChanges, error) {
	changes := accountChanges{text: map[string]*string{}}
	for _, field := range accountTextFields {
		if !params.has(field) {
			continue
		}
		text, err := params.text(field)
		if err != nil {
			return changes, err
		}
		stripped := rubyStrip(text)
		changes.text[field] = rubyPresence(&stripped)
	}
	if name, ok := changes.textValue("name"); ok && name == nil {
		return changes, invalidParam("name")
	}
	if subtype, _ := changes.textValue("subtype"); subtype != nil && !slices.Contains(accountableSubtypeOrder[accountableType], *subtype) {
		return changes, invalidParam("subtype")
	}
	if err := readAccountFlags(params, &changes); err != nil {
		return changes, err
	}
	return changes, readAvailableCredit(params, accountableType, &changes)
}

func readAccountFlags(params jsonParams, changes *accountChanges) error {
	for _, flag := range []struct {
		name   string
		target **bool
	}{{"active", &changes.active}, {"exclude_from_reports", &changes.excludeFromReports}} {
		if !params.has(flag.name) {
			continue
		}
		value, err := params.boolean(flag.name)
		if err != nil {
			return err
		}
		*flag.target = &value
	}
	if params.has("balance") {
		balance, err := params.amount("balance")
		if err != nil {
			return err
		}
		changes.balance = &balance
	}
	return nil
}

// AccountsController#available_credit_param
func readAvailableCredit(params jsonParams, accountableType string, changes *accountChanges) error {
	if !params.has("available_credit") {
		return nil
	}
	if accountableType != "CreditCard" {
		return invalidParam("available_credit")
	}
	changes.hasAvailableCredit = true
	if params["available_credit"] == nil {
		return nil
	}
	amount, err := params.amount("available_credit")
	if err != nil {
		return err
	}
	if amount.IsNegative() {
		return invalidParam("available_credit")
	}
	changes.availableCredit = &amount
	return nil
}

func knownAccountable(accountableType *string) bool {
	_, ok := accountableSubtypeOrder[deref(accountableType)]
	return ok
}

// updateAccount is AccountsController#update.
func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.writableAccountRow(w, r, req)
	if !ok {
		return
	}
	share, err := s.requestedShare(ctx, req, row.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	changes, err := requestedAccountChanges(req.params, deref(row.AccountableType))
	if writeParamError(w, err) {
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !changes.any() && share == nil {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf(msgInvalidParam, "body"))
		return
	}
	if changes.any() && !mayEditAccount(row.OwnerID, row.SharePermission, req.current) {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	if changes.balance != nil && row.Linked {
		writeError(w, http.StatusUnprocessableEntity, msgSyncedAccount)
		return
	}
	s.saveAccountUpdate(w, r, req, row, share, changes)
}

// writableAccountRow finds the account of AccountsController#account; ok is
// false when the request was answered or handed to Rails.
func (s *Server) writableAccountRow(w http.ResponseWriter, r *http.Request, req *writeRequest) (store.GetAccessibleAccountRow, bool) {
	id, kind := pathRecordID(r, "id")
	if kind == idForRails {
		s.handToRails(w, r, req.body)
		return store.GetAccessibleAccountRow{}, false
	}
	var row store.GetAccessibleAccountRow
	found := false
	if kind == idCanonical {
		var err error
		row, found, err = s.visibleAccount(r.Context(), req.current, id)
		if err != nil {
			internalError(w, r, err)
			return row, false
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, msgNotFound)
		return row, false
	}
	if !knownAccountable(row.AccountableType) {
		s.handToRails(w, r, req.body)
		return row, false
	}
	return row, true
}

func (s *Server) requestedShare(ctx context.Context, req *writeRequest, accountID string) (*store.GetAccountShareRow, error) {
	if !req.params.has("include_in_finances") {
		return nil, nil
	}
	share, err := s.queries.GetAccountShare(ctx, store.GetAccountShareParams{AccountID: accountID, UserID: req.current.User.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load share: %w", err)
	}
	return &share, nil
}

// writeParamError answers an InvalidParam as Rails does.
func writeParamError(w http.ResponseWriter, err error) bool {
	var invalid paramError
	if errors.As(err, &invalid) {
		writeError(w, http.StatusUnprocessableEntity, invalid.Error())
		return true
	}
	return false
}

// AccountPolicy#update?: the owner, or a full_control share.
func mayEditAccount(ownerID, sharePermission *string, current *Current) bool {
	return deref(ownerID) == current.User.ID || deref(sharePermission) == "full_control"
}

// accountUpdate is what saveAccountUpdate writes, read and checked before
// the transaction.
type accountUpdate struct {
	row             store.GetAccessibleAccountRow
	state           store.GetAccountWriteStateRow
	share           *store.GetAccountShareRow
	includeFinances bool
	changes         accountChanges
	availableCredit *decimal.Decimal
}

func (s *Server) saveAccountUpdate(w http.ResponseWriter, r *http.Request, req *writeRequest, row store.GetAccessibleAccountRow, share *store.GetAccountShareRow, changes accountChanges) {
	ctx := r.Context()
	update, status, message, err := s.prepareAccountUpdate(ctx, req, row, share, changes)
	if errors.Is(err, errLeaveToRails) {
		s.handToRails(w, r, req.body)
		return
	}
	if writeParamError(w, err) {
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if message != "" {
		writeError(w, status, message)
		return
	}
	now := time.Now()
	var syncIDs []string
	err = s.inTx(ctx, func(q *store.Queries) error {
		var err error
		syncIDs, err = applyAccountUpdate(ctx, q, req.current, update, now)
		return err
	})
	var invalid validationError
	if errors.As(err, &invalid) {
		writeError(w, http.StatusUnprocessableEntity, invalid.message)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.enqueueSyncJobs(ctx, req.current, syncIDs); err != nil {
		internalError(w, r, err)
		return
	}
	s.writeAccountDetails(w, r, req.current, row.ID)
}

// prepareAccountUpdate checks what Rails checks inside its transaction
// before anything is written, and finds the cases Go leaves to Rails.
// A non-empty message is the error Rails answers with.
func (s *Server) prepareAccountUpdate(ctx context.Context, req *writeRequest, row store.GetAccessibleAccountRow, share *store.GetAccountShareRow, changes accountChanges) (accountUpdate, int, string, error) {
	update := accountUpdate{row: row, share: share, changes: changes}
	if share != nil {
		include, err := req.params.boolean("include_in_finances")
		if err != nil {
			return update, 0, "", err
		}
		update.includeFinances = include
	}
	if !changes.any() {
		return update, 0, "", nil
	}
	state, err := s.queries.GetAccountWriteState(ctx, row.ID)
	if err != nil {
		return update, 0, "", fmt.Errorf("load account: %w", err)
	}
	update.state = state
	if err := s.leftToRails(changes, state); err != nil {
		return update, 0, "", err
	}
	if changes.availableCredit != nil {
		rounded := changes.availableCredit.Round(2)
		if rounded.Abs().GreaterThanOrEqual(decimal.New(1, 8)) {
			return update, http.StatusUnprocessableEntity, msgNumberTooLarge, nil
		}
		update.availableCredit = &rounded
	}
	family, err := s.queries.GetUserFamilyForUpdate(ctx, *state.OwnerID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return update, 0, "", fmt.Errorf("load owner: %w", err)
	}
	if errors.Is(err, pgx.ErrNoRows) || family != req.current.Family.ID {
		return update, http.StatusUnprocessableEntity, msgOwnerFamily, nil
	}
	return update, 0, "", nil
}

// leftToRails finds what Go does not port of an account save: an account
// without an owner (Rails assigns one), balance or currency; a new
// institution domain, which fetches a logo through Rails.cache pacing; and
// a balance to sync without a jobs client.
func (s *Server) leftToRails(changes accountChanges, state store.GetAccountWriteStateRow) error {
	if state.OwnerID == nil || state.Balance == "" || state.Currency == nil {
		return errLeaveToRails
	}
	if domain, ok := changes.textValue("institution_domain"); ok {
		if !sameOptional(normalizeInstitutionDomain(domain), state.InstitutionDomain) {
			return errLeaveToRails
		}
	}
	if changes.balance != nil && s.jobs == nil {
		return errLeaveToRails
	}
	return nil
}

func sameOptional(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// applyAccountUpdate is the transaction of AccountsController#update: the
// share's include_in_finances, then Account::UserUpdate#save and the
// active toggle. It returns the syncs to enqueue SyncJob for.
func applyAccountUpdate(ctx context.Context, q *store.Queries, current *Current, update accountUpdate, now time.Time) ([]string, error) {
	if share := update.share; share != nil && share.IncludeInFinances != update.includeFinances {
		err := q.UpdateAccountShareFinances(ctx, store.UpdateAccountShareFinancesParams{
			ID: share.ID, IncludeInFinances: update.includeFinances, Now: pgTimestamp(now),
		})
		if err != nil {
			return nil, fmt.Errorf("update share: %w", err)
		}
	}
	if !update.changes.any() {
		return nil, nil
	}
	account, err := q.LockAccountForWrite(ctx, update.row.ID)
	if err != nil {
		return nil, fmt.Errorf("lock account: %w", err)
	}
	balance, err := applyBalanceChange(ctx, q, current, update, account, now)
	if err != nil {
		return nil, err
	}
	if err := saveAccountable(ctx, q, current, update, now); err != nil {
		return nil, err
	}
	if err := saveAccountRow(ctx, q, current, update.changes, account, balance, now); err != nil {
		return nil, err
	}
	if update.changes.balance == nil {
		return nil, nil
	}
	target := syncable{Type: "Account", ID: account.ID, FamilyID: account.FamilyID}
	syncID, err := syncLater(ctx, q, target, now)
	return []string{syncID}, err
}

// applyBalanceChange is Account::CurrentBalanceManager#set_current_balance
// for a manual account, when the balance differs. It returns the balance
// the account row ends with.
func applyBalanceChange(ctx context.Context, q *store.Queries, current *Current, update accountUpdate, account store.LockAccountForWriteRow, now time.Time) (decimal.Decimal, error) {
	old, err := decimal.NewFromString(account.Balance)
	if err != nil {
		return old, fmt.Errorf("account balance %q: %w", account.Balance, err)
	}
	balance := update.changes.balance
	if balance == nil || balance.Equal(old) {
		return old, nil
	}
	target := valuationAccount{ID: account.ID, AccountableType: deref(update.row.AccountableType), Currency: deref(account.Currency)}
	usesOpeningBalance, err := tracksWithTransactions(ctx, q, target)
	if err != nil {
		return old, err
	}
	day := today(current.Location)
	if usesOpeningBalance {
		return *balance, adjustOpeningBalance(ctx, q, current, target, balance.Sub(old), day, now)
	}
	existing, err := findValuationOnDate(ctx, q, account.ID, day)
	if err != nil {
		return old, err
	}
	_, err = reconcileBalance(ctx, q, target, existing, *balance, day, current, now)
	return *balance, err
}

// A cash account without reconciliations is tracked with transactions, so
// its opening balance moves instead of a balance update being added.
func tracksWithTransactions(ctx context.Context, q *store.Queries, account valuationAccount) (bool, error) {
	if account.AccountableType == "Loan" {
		return false, nil
	}
	hasReconciliation, err := q.AccountHasReconciliation(ctx, account.ID)
	if err != nil {
		return false, fmt.Errorf("account reconciliations: %w", err)
	}
	return !hasReconciliation, nil
}

// adjustOpeningBalance is Account::OpeningBalanceManager#set_opening_balance
// with the old opening balance plus delta and no date.
func adjustOpeningBalance(ctx context.Context, q *store.Queries, current *Current, account valuationAccount, delta decimal.Decimal, day Date, now time.Time) error {
	anchor, err := q.GetOpeningAnchor(ctx, account.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		date, err := defaultOpeningDate(ctx, q, account.ID, day)
		if err != nil {
			return err
		}
		_, err = createValuationEntry(ctx, q, account, "opening_anchor", delta, date, current, now)
		return err
	}
	if err != nil {
		return fmt.Errorf("load opening balance: %w", err)
	}
	amount, err := decimal.NewFromString(anchor.Amount)
	if err != nil {
		return fmt.Errorf("opening balance %q: %w", anchor.Amount, err)
	}
	before := valuationEntry{ID: anchor.ID, Date: Date{anchor.Date.Time}, Amount: amount, Currency: anchor.Currency, Name: anchor.Name, Kind: "opening_anchor"}
	after := before
	after.Amount = amount.Add(delta)
	return saveValuationEntry(ctx, q, account, before, after, current, now)
}

// OpeningBalanceManager#default_date: two years back, or the day before the
// oldest entry when that is earlier.
func defaultOpeningDate(ctx context.Context, q *store.Queries, accountID string, day Date) (Date, error) {
	twoYearsAgo := day.addMonths(-24)
	oldest, err := q.AccountOldestEntryDate(ctx, store.AccountOldestEntryDateParams{AccountID: accountID})
	if err != nil {
		return day, fmt.Errorf("oldest entry date: %w", err)
	}
	if !oldest.Valid {
		return twoYearsAgo, nil
	}
	beforeOldest := Date{oldest.Time}.addDays(-1)
	if beforeOldest.Before(twoYearsAgo.Time) {
		return beforeOldest, nil
	}
	return twoYearsAgo, nil
}

// saveAccountable is the nested accountable save and its
// lock_saved_attributes!: subtype and available_credit.
func saveAccountable(ctx context.Context, q *store.Queries, current *Current, update accountUpdate, now time.Time) error {
	subtype, hasSubtype := update.changes.textValue("subtype")
	if !hasSubtype && !update.changes.hasAvailableCredit {
		return nil
	}
	accountable, err := q.GetAccountableForWrite(ctx, update.row.ID)
	if err != nil {
		return fmt.Errorf("load accountable: %w", err)
	}
	locks := map[string]string{}
	stamp := railsTime(now, current.Location)
	newSubtype := accountable.Subtype
	if hasSubtype && !sameOptional(subtype, accountable.Subtype) {
		newSubtype = subtype
		locks["subtype"] = stamp
	}
	credit, err := numericDecimal(accountable.AvailableCredit)
	if err != nil {
		return err
	}
	if update.changes.hasAvailableCredit && !sameDecimal(update.availableCredit, credit) {
		credit = update.availableCredit
		locks["available_credit"] = stamp
	}
	if len(locks) == 0 {
		return nil
	}
	return writeAccountable(ctx, q, deref(update.state.AccountableType), deref(update.state.AccountableID), newSubtype, credit, locks, now)
}

func writeAccountable(ctx context.Context, q *store.Queries, accountableType, id string, subtype *string, credit *decimal.Decimal, locks map[string]string, now time.Time) error {
	encoded, err := json.Marshal(locks)
	if err != nil {
		return fmt.Errorf("encode locks: %w", err)
	}
	updatedAt := pgTimestamp(now)
	switch accountableType {
	case "Depository":
		err = q.UpdateDepositoryForWrite(ctx, store.UpdateDepositoryForWriteParams{ID: id, Subtype: subtype, Locks: encoded, UpdatedAt: updatedAt})
	case "CreditCard":
		err = q.UpdateCreditCardForWrite(ctx, store.UpdateCreditCardForWriteParams{
			ID: id, Subtype: subtype, AvailableCredit: decimalText(credit), Locks: encoded, UpdatedAt: updatedAt,
		})
	case "Loan":
		err = q.UpdateLoanForWrite(ctx, store.UpdateLoanForWriteParams{ID: id, Subtype: subtype, Locks: encoded, UpdatedAt: updatedAt})
	default:
		return fmt.Errorf("accountable %s not ported", accountableType)
	}
	if err != nil {
		return fmt.Errorf("update %s: %w", accountableType, err)
	}
	return nil
}

// saveAccountRow writes the account's own attributes, the locks on those
// that changed, the active toggle and the touch, in one statement.
func saveAccountRow(ctx context.Context, q *store.Queries, current *Current, changes accountChanges, account store.LockAccountForWriteRow, balance decimal.Decimal, now time.Time) error {
	stamp := railsTime(now, current.Location)
	locks := map[string]string{}
	columns := map[string]**string{
		"name": &account.Name, "institution_name": &account.InstitutionName,
		"institution_domain": &account.InstitutionDomain, "notes": &account.Notes,
	}
	for field, column := range columns {
		value, ok := changes.textValue(field)
		if field == "institution_domain" {
			value = normalizeInstitutionDomain(value)
		}
		if ok && !sameOptional(value, *column) {
			*column = value
			locks[field] = stamp
		}
	}
	if changes.excludeFromReports != nil && *changes.excludeFromReports != account.ExcludeFromReports {
		account.ExcludeFromReports = *changes.excludeFromReports
		locks["exclude_from_reports"] = stamp
	}
	status, disabledAt := toggledStatus(changes.active, deref(account.Status), account.DisabledAt, now)
	encoded, err := json.Marshal(locks)
	if err != nil {
		return fmt.Errorf("encode locks: %w", err)
	}
	err = q.UpdateAccountForWrite(ctx, store.UpdateAccountForWriteParams{
		ID: account.ID, Name: account.Name, InstitutionName: account.InstitutionName,
		InstitutionDomain: account.InstitutionDomain, Notes: account.Notes,
		ExcludeFromReports: account.ExcludeFromReports, Balance: balance.String(),
		Status: &status, DisabledAt: disabledAt, Locks: encoded, UpdatedAt: pgTimestamp(now),
	})
	if err != nil {
		return fmt.Errorf("update account: %w", err)
	}
	return nil
}

// toggledStatus is enable! of a disabled account and disable! of any other.
func toggledStatus(active *bool, status string, disabledAt pgtype.Timestamp, now time.Time) (string, pgtype.Timestamp) {
	switch {
	case active == nil:
		return status, disabledAt
	case *active && status == "disabled":
		return "active", pgtype.Timestamp{}
	case !*active && status != "disabled":
		return "disabled", pgTimestamp(now)
	}
	return status, disabledAt
}

func numericDecimal(value pgtype.Numeric) (*decimal.Decimal, error) {
	if !value.Valid {
		return nil, nil
	}
	text, err := numericText(value)
	if err != nil {
		return nil, err
	}
	parsed, err := decimal.NewFromString(text)
	if err != nil {
		return nil, fmt.Errorf("numeric %q: %w", text, err)
	}
	return &parsed, nil
}

func sameDecimal(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func decimalText(value *decimal.Decimal) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}

func (s *Server) writeAccountDetails(w http.ResponseWriter, r *http.Request, current *Current, id string) {
	row, found, err := s.visibleAccount(r.Context(), current, id)
	if err == nil && !found {
		err = fmt.Errorf("account %s gone after its update", id)
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	body, err := s.accountDetails(r.Context(), current, row)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

// destroyAccount is AccountsController#destroy: Account#destroy_later
// marks it pending_deletion and enqueues DestroyJob once that commits.
func (s *Server) destroyAccount(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.writableAccountRow(w, r, req)
	if !ok {
		return
	}
	if deref(row.OwnerID) != req.current.User.ID {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	if row.Linked {
		writeError(w, http.StatusUnprocessableEntity, msgUnlinkFirst)
		return
	}
	if s.jobs == nil {
		s.handToRails(w, r, req.body)
		return
	}
	var previous string
	err := s.inTx(ctx, func(q *store.Queries) error {
		var err error
		previous, err = markForDeletion(ctx, q, row.ID, time.Now())
		return err
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.enqueueJob(ctx, req.current, "DestroyJob", railsjobs.Record("Account", row.ID)); err != nil {
		s.restoreAfterFailedEnqueue(w, r, row.ID, previous, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// markForDeletion is the mark_for_deletion! event under the row lock. It
// returns the status the account had.
func markForDeletion(ctx context.Context, q *store.Queries, id string, now time.Time) (string, error) {
	account, err := q.LockAccountForWrite(ctx, id)
	if err != nil {
		return "", fmt.Errorf("lock account: %w", err)
	}
	status := deref(account.Status)
	disabledAt := account.DisabledAt
	switch status {
	case "draft", "active":
		disabledAt = pgtype.Timestamp{}
	case "disabled":
	default:
		return status, fmt.Errorf("account %s cannot be marked for deletion from %q", id, status)
	}
	err = q.UpdateAccountStatus(ctx, store.UpdateAccountStatusParams{
		ID: id, Status: ptr("pending_deletion"), DisabledAt: disabledAt, UpdatedAt: pgTimestamp(now),
	})
	if err != nil {
		return status, fmt.Errorf("mark account for deletion: %w", err)
	}
	return status, nil
}

// restoreAfterFailedEnqueue is Account#restore_status_after_failed_enqueue;
// Rails then raises the enqueue error.
func (s *Server) restoreAfterFailedEnqueue(w http.ResponseWriter, r *http.Request, id, previous string, cause error) {
	err := s.queries.RestoreAccountStatus(r.Context(), store.RestoreAccountStatusParams{ID: id, Status: &previous})
	if err != nil {
		internalError(w, r, fmt.Errorf("%w; restore account status: %w", cause, err))
		return
	}
	internalError(w, r, fmt.Errorf("enqueue DestroyJob: %w", cause))
}

func ptr[T any](value T) *T { return &value }
