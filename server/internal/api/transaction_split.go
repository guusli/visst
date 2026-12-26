package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

const (
	minSplitParts = 2
	maxSplitParts = 50
)

// splitRefusals are Transaction::Split::Refused's messages, under api.errors.split.
var splitRefusals = map[string]string{
	"not_possible":      "This transaction can't be split. It may be pending, excluded or a transfer.",
	"wrong_total":       "The parts must add up to the whole amount.",
	"changed_meanwhile": "The split was changed in the meantime. Reload and try again.",
	"not_split":         "This transaction isn't split.",
	"part_is_transfer":  "One of the parts is a transfer. Unlink the transfer first.",
}

func splitRefused(key string) error { return unprocessableError(splitRefusals[key]) }

// splitPart is one part TransactionsController#requested_parts reads.
type splitPart struct {
	id         *string
	name       string
	amount     decimal.Decimal
	categoryID *string
}

// splitChange runs inside Transaction::Split#with_lock.
type splitChange func(ctx context.Context, split *splitWrite) error

// splitTransaction is TransactionsController#split with Transaction::Split#save!.
func (s *Server) splitTransaction(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	s.changeSplit(w, r, func(ctx context.Context) (splitChange, error) {
		parts, err := s.requestedParts(ctx, req.current, req.params)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, split *splitWrite) error { return split.save(ctx, parts) }, nil
	})
}

// unsplitTransaction is TransactionsController#unsplit with Transaction::Split#remove!.
func (s *Server) unsplitTransaction(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	s.changeSplit(w, r, func(context.Context) (splitChange, error) {
		return func(ctx context.Context, split *splitWrite) error { return split.remove(ctx) }, nil
	})
}

// changeSplit is TransactionsController#change_split: the split of the
// requested transaction or of the original it is a part of, changed under
// the lock, then the original's account sync and its details.
func (s *Server) changeSplit(w http.ResponseWriter, r *http.Request, prepare func(context.Context) (splitChange, error)) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	if !permission(entry.Permission).update() {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	change, err := prepare(ctx)
	if s.writeFailed(w, r, err) {
		return
	}
	original, err := s.splitOriginal(ctx, current, entry)
	if s.writeFailed(w, r, err) {
		return
	}
	var split *splitWrite
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		split, err = s.lockSplit(ctx, s.queries.WithTx(tx), current, original)
		if err != nil {
			return err
		}
		return change(ctx, split)
	})
	if s.writeFailed(w, r, err) {
		return
	}
	if err := split.syncAccountLater(ctx, accountSyncs{server: s, current: current}); err != nil {
		internalError(w, r, err)
		return
	}
	s.renderTransactionDetails(w, r, original.ID)
}

// splitOriginal is Transaction::Split.new(entry).entry. Rails answers when
// it would not render the original's details as Go does, and when saving
// the original would fail its date validation.
func (s *Server) splitOriginal(ctx context.Context, current *Current, entry store.TransactionEntryRow) (store.TransactionEntryRow, error) {
	original := entry
	if entry.ParentEntryID != nil {
		parent, err := s.queries.TransactionEntry(ctx, store.TransactionEntryParams{EntryID: *entry.ParentEntryID, UserID: &current.User.ID})
		if err != nil {
			return original, fmt.Errorf("split original %s: %w", *entry.ParentEntryID, err)
		}
		original = parent
	}
	if _, err := s.transactionDetails(ctx, current, original); err != nil {
		return original, err
	}
	written, err := s.loadEntryEdit(ctx, s.queries, original.ID)
	if err != nil {
		return original, err
	}
	if written.validate(current.Location) != nil {
		return original, errLeaveToRails
	}
	return original, nil
}

// requestedParts is TransactionsController#requested_parts.
func (s *Server) requestedParts(ctx context.Context, current *Current, body writeParams) ([]splitPart, error) {
	items, ok := body["parts"].([]any)
	if !ok || len(items) < minSplitParts || len(items) > maxSplitParts {
		return nil, invalidParam("parts")
	}
	objects := make([]writeParams, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, invalidParam("parts")
		}
		objects = append(objects, writeParams(object))
	}
	parts := make([]splitPart, 0, len(objects))
	for _, object := range objects {
		part, err := s.requestedPart(ctx, current, object)
		if err != nil {
			return nil, err
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func (s *Server) requestedPart(ctx context.Context, current *Current, values writeParams) (splitPart, error) {
	amount, err := values.amount("amount")
	if err != nil {
		return splitPart{}, err
	}
	if amount.IsZero() {
		return splitPart{}, invalidParam("amount")
	}
	name, err := values.text("name")
	if err != nil {
		return splitPart{}, err
	}
	name = strings.Trim(name, rubyWhitespace)
	if rubyBlank(name) {
		return splitPart{}, invalidParam("name")
	}
	categoryID, err := s.categoryParam(ctx, current, values["category_id"])
	if err != nil {
		return splitPart{}, err
	}
	part := splitPart{name: name, amount: amount, categoryID: categoryID}
	if paramPresent(values["id"]) {
		id := paramToS(values["id"])
		part.id = &id
	}
	return part, nil
}

// splitWrite is a Transaction::Split under its lock: the original entry
// and its transaction as they are now.
type splitWrite struct {
	queries     *store.Queries
	current     *Current
	server      *Server
	now         time.Time
	lastCreated time.Time
	entry       store.LockSplitEntryRow
	transaction store.LockSplitTransactionRow
	amount      decimal.Decimal
	loader      *transactionLoader
}

// lockSplit is Transaction::Split#with_lock: the original's transaction,
// the original, then its parts' transfers and transactions.
func (s *Server) lockSplit(ctx context.Context, queries *store.Queries, current *Current, original store.TransactionEntryRow) (*splitWrite, error) {
	transaction, err := queries.LockSplitTransaction(ctx, deref(original.TransactionID))
	if err != nil {
		return nil, fmt.Errorf("lock transaction of %s: %w", original.ID, err)
	}
	entry, err := queries.LockSplitEntry(ctx, original.ID)
	if err != nil {
		return nil, fmt.Errorf("lock entry %s: %w", original.ID, err)
	}
	if err := queries.LockSplitPartTransfers(ctx, original.ID); err != nil {
		return nil, fmt.Errorf("lock transfers of the parts of %s: %w", original.ID, err)
	}
	if err := queries.LockSplitPartTransactions(ctx, original.ID); err != nil {
		return nil, fmt.Errorf("lock the parts of %s: %w", original.ID, err)
	}
	amount, err := decimal.NewFromString(entry.Amount)
	if err != nil {
		return nil, fmt.Errorf("entry %s amount: %w", original.ID, err)
	}
	return &splitWrite{
		queries: queries, current: current, server: s, now: time.Now(),
		entry: entry, transaction: transaction, amount: amount,
	}, nil
}

// Transaction::Split#possible?
func (sw *splitWrite) possible() bool {
	transfer := slices.Contains(transferKinds, sw.transaction.Kind)
	return sw.entry.SplitParent || !(transfer || sw.transaction.Pending || sw.entry.Excluded)
}

// save is Transaction::Split#save! once the lock is held.
func (sw *splitWrite) save(ctx context.Context, wanted []splitPart) error {
	if !sw.possible() {
		return splitRefused("not_possible")
	}
	if !sw.totalMatches(wanted) {
		return splitRefused("wrong_total")
	}
	existing, err := sw.parts(ctx)
	if err != nil {
		return err
	}
	kept, err := keptPartIDs(wanted, existing)
	if err != nil {
		return err
	}
	if err := sw.removeParts(ctx, existing, kept); err != nil {
		return err
	}
	for _, part := range wanted {
		if err := sw.savePart(ctx, part, existing); err != nil {
			return err
		}
	}
	return sw.updateOriginal(ctx, true, true)
}

// remove is Transaction::Split#remove! once the lock is held.
func (sw *splitWrite) remove(ctx context.Context) error {
	if !sw.entry.SplitParent {
		return splitRefused("not_split")
	}
	existing, err := sw.parts(ctx)
	if err != nil {
		return err
	}
	if err := sw.removeParts(ctx, existing, nil); err != nil {
		return err
	}
	return sw.updateOriginal(ctx, false, sw.entry.UserModified)
}

func (sw *splitWrite) totalMatches(wanted []splitPart) bool {
	total := decimal.Zero
	for _, part := range wanted {
		total = total.Add(part.amount)
	}
	return total.Equal(sw.amount)
}

// splitParts are Transaction::Split#parts, in the order they were added.
type splitParts []store.SplitPartsForSaveRow

func (p splitParts) find(id string) (store.SplitPartsForSaveRow, bool) {
	for _, part := range p {
		if part.ID == id {
			return part, true
		}
	}
	return store.SplitPartsForSaveRow{}, false
}

func (sw *splitWrite) parts(ctx context.Context) (splitParts, error) {
	rows, err := sw.queries.SplitPartsForSave(ctx, &sw.entry.ID)
	if err != nil {
		return nil, fmt.Errorf("parts of %s: %w", sw.entry.ID, err)
	}
	return rows, nil
}

// keptPartIDs are the ids the request names; each must be a part, once.
func keptPartIDs(wanted []splitPart, existing splitParts) ([]string, error) {
	kept := []string{}
	for _, part := range wanted {
		if part.id == nil {
			continue
		}
		if _, ok := existing.find(*part.id); !ok || slices.Contains(kept, *part.id) {
			return nil, splitRefused("changed_meanwhile")
		}
		kept = append(kept, *part.id)
	}
	return kept, nil
}

// removeParts is remove_part! for every part not kept.
func (sw *splitWrite) removeParts(ctx context.Context, existing splitParts, kept []string) error {
	for _, part := range existing {
		if slices.Contains(kept, part.ID) {
			continue
		}
		if slices.Contains(transferKinds, part.Kind) {
			return splitRefused("part_is_transfer")
		}
		if err := destroyEntry(ctx, sw.queries, part.ID, sw.now); err != nil {
			return err
		}
	}
	return nil
}

func (sw *splitWrite) savePart(ctx context.Context, part splitPart, existing splitParts) error {
	if part.id == nil {
		return sw.addPart(ctx, part)
	}
	row, _ := existing.find(*part.id)
	return sw.updatePart(ctx, row, part)
}

// addPart is Transaction::Split#add_part!: a transaction like the
// original's with the part's category, under a new part entry.
func (sw *splitWrite) addPart(ctx context.Context, part splitPart) error {
	extra, err := sw.partExtra()
	if err != nil {
		return err
	}
	locked, err := sw.partLocks(part.categoryID)
	if err != nil {
		return err
	}
	created := sw.createdAt()
	transactionID, err := sw.queries.InsertSplitPartTransaction(ctx, store.InsertSplitPartTransactionParams{
		CategoryID: part.categoryID, MerchantID: sw.transaction.MerchantID, Kind: sw.transaction.Kind,
		Extra: extra, LockedAttributes: locked, Now: pgTimestamp(created),
	})
	if err != nil {
		return fmt.Errorf("insert part transaction of %s: %w", sw.entry.ID, err)
	}
	if err := sw.insertPartEntry(ctx, part, transactionID, created); err != nil {
		return err
	}
	if err := sw.copyTags(ctx, transactionID); err != nil {
		return err
	}
	return sw.recordCategoryUsage(ctx, part.categoryID)
}

func (sw *splitWrite) insertPartEntry(ctx context.Context, part splitPart, transactionID string, created time.Time) error {
	var amount pgtype.Numeric
	if err := amount.Scan(part.amount.String()); err != nil {
		return fmt.Errorf("part amount: %w", err)
	}
	err := sw.queries.InsertSplitPartEntry(ctx, store.InsertSplitPartEntryParams{
		AccountID: sw.entry.AccountID, ParentEntryID: &sw.entry.ID, Date: sw.entry.Date, Currency: sw.entry.Currency,
		ImportLocked: sw.entry.ImportLocked, ReconciledStatus: sw.entry.ReconciledStatus, Name: part.name,
		Amount: amount, TransactionID: &transactionID, Now: pgTimestamp(created),
	})
	if err != nil {
		return fmt.Errorf("insert part entry of %s: %w", sw.entry.ID, err)
	}
	return nil
}

// createdAt is Time.current for each new part, later than the one before,
// so the parts keep the order they were added in.
func (sw *splitWrite) createdAt() time.Time {
	created := railsNow()
	if !created.After(sw.lastCreated) {
		created = sw.lastCreated.Add(time.Microsecond)
	}
	sw.lastCreated = created
	return created
}

// partExtra is the new transaction's extra: {} with the original's
// exchange rate, if it has one, as Transaction#exchange_rate= sets it. A
// rate that is not a positive number fails validation; Rails answers that.
func (sw *splitWrite) partExtra() ([]byte, error) {
	var rate any
	decoder := json.NewDecoder(strings.NewReader(sw.transaction.ExchangeRate))
	decoder.UseNumber()
	if err := decoder.Decode(&rate); err != nil {
		return nil, fmt.Errorf("exchange rate of %s: %w", sw.transaction.ID, err)
	}
	if !rubyPresentJSON(rate) {
		return []byte("{}"), nil
	}
	number, ok := rate.(json.Number)
	if !ok {
		return nil, errLeaveToRails
	}
	value, err := strconv.ParseFloat(number.String(), 64)
	if err != nil || math.IsInf(value, 0) || value <= 0 {
		return nil, errLeaveToRails
	}
	return []byte(`{"exchange_rate": ` + rubyFloatToS(value) + `, "exchange_rate_invalid": false}`), nil
}

// rubyPresentJSON is Object#present? for a value read from a JSON column.
func rubyPresentJSON(value any) bool {
	switch v := value.(type) {
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return rubyPresent(v)
	}
}

// partLocks is the new transaction's locked_attributes once keep_category!
// has locked a chosen category.
func (sw *splitWrite) partLocks(categoryID *string) ([]byte, error) {
	locked := map[string]string{}
	if categoryID != nil {
		locked["category_id"] = lockStamp(time.Now(), sw.current.Location)
	}
	value, err := json.Marshal(locked)
	if err != nil {
		return nil, fmt.Errorf("part locks: %w", err)
	}
	return value, nil
}

// copyTags gives the new transaction the original's tags (tag_ids=).
func (sw *splitWrite) copyTags(ctx context.Context, transactionID string) error {
	tagIDs, err := sw.queries.TransactionTaggedIDs(ctx, &sw.transaction.ID)
	if err != nil {
		return fmt.Errorf("tags of %s: %w", sw.transaction.ID, err)
	}
	for _, tagID := range tagIDs {
		err := sw.queries.InsertTransactionTagging(ctx, store.InsertTransactionTaggingParams{
			TagID: tagID, TransactionID: &transactionID, Now: pgTimestamp(time.Now()),
		})
		if err != nil {
			return fmt.Errorf("tag part %s: %w", transactionID, err)
		}
	}
	return nil
}

// recordCategoryUsage is Transaction#record_category_usage! after a new category.
func (sw *splitWrite) recordCategoryUsage(ctx context.Context, categoryID *string) error {
	if categoryID == nil {
		return nil
	}
	err := sw.queries.TouchCategoryLastUsed(ctx, store.TouchCategoryLastUsedParams{ID: *categoryID, Now: pgTimestamp(time.Now())})
	if err != nil {
		return fmt.Errorf("record category usage: %w", err)
	}
	return nil
}

// updatePart is Transaction::Split#update_part!: the part keeps its notes,
// tags and attachments.
func (sw *splitWrite) updatePart(ctx context.Context, existing store.SplitPartsForSaveRow, part splitPart) error {
	amount, err := decimal.NewFromString(existing.Amount)
	if err != nil {
		return fmt.Errorf("part %s amount: %w", existing.ID, err)
	}
	transfer := slices.Contains(transferKinds, existing.Kind)
	if transfer && !amount.Equal(part.amount) {
		return splitRefused("part_is_transfer")
	}
	newCategory := !sameID(existing.CategoryID, part.categoryID)
	if newCategory {
		editable, err := sw.categoryEditable(ctx, existing.TransactionID)
		if err != nil {
			return err
		}
		if !editable {
			return splitRefused("part_is_transfer")
		}
	}
	if existing.Name != part.name || !amount.Equal(part.amount) {
		if err := sw.updatePartEntry(ctx, existing.ID, part); err != nil {
			return err
		}
	}
	if !newCategory {
		return nil
	}
	return sw.changePartCategory(ctx, existing.TransactionID, part.categoryID)
}

func (sw *splitWrite) updatePartEntry(ctx context.Context, id string, part splitPart) error {
	var amount pgtype.Numeric
	if err := amount.Scan(part.amount.String()); err != nil {
		return fmt.Errorf("part amount: %w", err)
	}
	err := sw.queries.UpdateSplitPartEntry(ctx, store.UpdateSplitPartEntryParams{Name: part.name, Amount: amount, Now: pgTimestamp(time.Now()), ID: id})
	if err != nil {
		return fmt.Errorf("update part %s: %w", id, err)
	}
	return nil
}

// changePartCategory saves the part's new category with its after_save
// callbacks (automatic claims superseded, the entry touched), then
// keep_category!.
func (sw *splitWrite) changePartCategory(ctx context.Context, transactionID string, categoryID *string) error {
	now := time.Now()
	err := sw.queries.UpdateSplitPartCategory(ctx, store.UpdateSplitPartCategoryParams{
		CategoryID: categoryID, Lock: categoryID != nil, Stamp: lockStamp(now, sw.current.Location),
		Now: pgTimestamp(now), ID: transactionID,
	})
	if err != nil {
		return fmt.Errorf("categorize part %s: %w", transactionID, err)
	}
	if err := sw.queries.SupersedeAutomaticCategoryClaims(ctx, transactionID); err != nil {
		return fmt.Errorf("supersede category claims of %s: %w", transactionID, err)
	}
	err = sw.queries.TouchTransactionEntry(ctx, store.TouchTransactionEntryParams{TransactionID: &transactionID, Now: pgTimestamp(now)})
	if err != nil {
		return fmt.Errorf("touch entry of %s: %w", transactionID, err)
	}
	return sw.recordCategoryUsage(ctx, categoryID)
}

// categoryEditable is Transaction#category_editable? of a part.
func (sw *splitWrite) categoryEditable(ctx context.Context, transactionID string) (bool, error) {
	if sw.loader == nil {
		loader, err := sw.server.newTransactionLoader(ctx, sw.current)
		if err != nil {
			return false, err
		}
		loader.queries = sw.queries
		sw.loader = loader
	}
	transaction, err := sw.loader.one(ctx, transactionID)
	if err != nil {
		return false, err
	}
	if transaction == nil {
		return false, fmt.Errorf("part transaction %s not found", transactionID)
	}
	return transaction.categoryEditable, nil
}

// updateOriginal is the original's update! of excluded (and user_modified),
// which also ends an auto-excluded mark on its transaction.
func (sw *splitWrite) updateOriginal(ctx context.Context, excluded, userModified bool) error {
	if err := sw.queries.ClearAutoExcludedPendingMark(ctx, sw.transaction.ID); err != nil {
		return fmt.Errorf("clear auto-excluded mark: %w", err)
	}
	if excluded == sw.entry.Excluded && userModified == sw.entry.UserModified {
		return nil
	}
	err := sw.queries.UpdateSplitOriginal(ctx, store.UpdateSplitOriginalParams{
		Excluded: excluded, UserModified: userModified, Now: pgTimestamp(time.Now()), ID: sw.entry.ID,
	})
	if err != nil {
		return fmt.Errorf("update split original %s: %w", sw.entry.ID, err)
	}
	return nil
}

// syncAccountLater is Entry#sync_account_later of the original, after commit.
func (sw *splitWrite) syncAccountLater(ctx context.Context, syncs accountSyncs) error {
	date := pgDate(sw.entry.Date)
	entry := &entryEdit{id: sw.entry.ID, accountID: sw.entry.AccountID, date: date, dateBefore: date}
	return entrySyncFollowUp(syncs, entry)(ctx)
}
