package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgNotEditable = "These fields can't be changed on this transaction: %s."
	minDateMessage = "Date must be greater than %s"
)

// entryValidationError is ActiveRecord::RecordInvalid on an entry.
type entryValidationError struct{ message string }

func (e entryValidationError) Error() string { return e.message }

// fieldChanges are the requested changes of TransactionsController#requested_changes:
// the fields present in the body, in the controller's order, checked and cast.
type fieldChanges struct {
	fields []string
	values map[string]any
}

func (c fieldChanges) has(field string) bool { return slices.Contains(c.fields, field) }

func (c *fieldChanges) set(field string, value any) {
	c.fields = append(c.fields, field)
	c.values[field] = value
}

// requestedChanges is TransactionsController#requested_changes with
// change_param for each field.
func (s *Server) requestedChanges(ctx context.Context, current *Current, body writeBody, fields []string) (fieldChanges, error) {
	changes := fieldChanges{values: map[string]any{}}
	var merchants map[string]bool
	for _, field := range fields {
		if !body.has(field) {
			continue
		}
		value, err := s.changeParam(ctx, current, body, field, &merchants)
		if err != nil {
			return changes, err
		}
		changes.set(field, value)
	}
	return changes, nil
}

func (s *Server) changeParam(ctx context.Context, current *Current, body writeBody, field string, merchants *map[string]bool) (any, error) {
	switch field {
	case "category_id":
		return s.categoryParam(ctx, current, body[field])
	case "merchant_id":
		return s.merchantParam(ctx, current, body[field], merchants)
	case "date":
		date, err := body.date(field)
		if err == nil && date == nil {
			err = invalidParam(field)
		}
		if err != nil {
			return nil, err
		}
		return *date, nil
	case "excluded", "one_time":
		return body.boolean(field)
	case "amount":
		return body.amount(field)
	case "name":
		name, err := body.text(field)
		if err == nil && rubyBlank(name) {
			err = invalidParam(field)
		}
		return name, err
	default:
		return body.text(field)
	}
}

// TransactionsController#category_id_param: nil clears the category.
func (s *Server) categoryParam(ctx context.Context, current *Current, value any) (*string, error) {
	if value == nil {
		return nil, nil
	}
	id, ok := paramUUID(value)
	if !ok {
		return nil, invalidParam("category_id")
	}
	found, err := s.queries.FamilyCategoryID(ctx, store.FamilyCategoryIDParams{FamilyID: current.Family.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidParam("category_id")
	}
	if err != nil {
		return nil, fmt.Errorf("find category %s: %w", id, err)
	}
	return &found, nil
}

// A merchant from Family#available_merchants_for; nil and false clear it.
func (s *Server) merchantParam(ctx context.Context, current *Current, value any, available *map[string]bool) (*string, error) {
	if value == nil || value == false {
		return nil, nil
	}
	id, ok := paramUUID(value)
	if !ok {
		return nil, invalidParam("merchant_id")
	}
	if *available == nil {
		ids, err := s.merchantIDs(ctx, current)
		if err != nil {
			return nil, fmt.Errorf("available merchants: %w", err)
		}
		*available = map[string]bool{}
		for _, merchantID := range ids.available() {
			(*available)[merchantID] = true
		}
	}
	if !(*available)[id] {
		return nil, invalidParam("merchant_id")
	}
	return &id, nil
}

// requestedTagIDs is TransactionsController#requested_tag_ids: every id must
// be one of the family's tags.
func (s *Server) requestedTagIDs(ctx context.Context, current *Current, body writeBody, name string) ([]string, error) {
	ids, err := body.list(name)
	if err != nil || len(ids) == 0 {
		return ids, err
	}
	found, err := s.familyTagIDs(ctx, current, ids)
	if err != nil {
		return nil, err
	}
	if len(found) != len(ids) {
		return nil, invalidParam(name)
	}
	return ids, nil
}

func (s *Server) familyTagIDs(ctx context.Context, current *Current, ids []string) ([]string, error) {
	cast := []string{}
	for _, id := range ids {
		if uuid, ok := railsUUID(id); ok {
			cast = append(cast, uuid)
		}
	}
	found, err := s.queries.FamilyTagIDs(ctx, store.FamilyTagIDsParams{FamilyID: current.Family.ID, Ids: cast})
	if err != nil {
		return nil, fmt.Errorf("family tags: %w", err)
	}
	return found, nil
}

// lockedAttributes is an Enrichable record's locked_attributes column.
type lockedAttributes struct {
	raw    []byte
	values map[string]json.RawMessage
}

func readLockedAttributes(raw []byte) (lockedAttributes, error) {
	locked := lockedAttributes{raw: raw}
	if raw == nil {
		return locked, nil
	}
	if err := json.Unmarshal(raw, &locked.values); err != nil {
		return locked, fmt.Errorf("locked_attributes: %w", err)
	}
	return locked, nil
}

// Enrichable#lock_attr!
func (l *lockedAttributes) lock(attribute, stamp string) error {
	if l.values == nil {
		return fmt.Errorf("lock %s: locked_attributes is null", attribute)
	}
	value, err := json.Marshal(stamp)
	if err != nil {
		return err
	}
	l.values[attribute] = value
	l.raw = nil
	return nil
}

// clear sets the column to {}, and tells whether that changed it.
func (l *lockedAttributes) clear() bool {
	changed := l.values == nil || len(l.values) > 0
	l.values = map[string]json.RawMessage{}
	l.raw = nil
	return changed
}

func (l lockedAttributes) column() ([]byte, error) {
	if l.raw != nil || l.values == nil {
		return l.raw, nil
	}
	return json.Marshal(l.values)
}

// entryEdit is an entry being saved, with what Rails' dirty tracking would
// call its saved changes.
type entryEdit struct {
	id, accountID, transactionID string
	parentEntryID                *string
	name                         string
	date, dateBefore             Date
	amount                       decimal.Decimal
	notes                        *string
	excluded                     bool
	userModified, importLocked   bool
	locked                       lockedAttributes
	written                      bool
}

func (s *Server) loadEntryEdit(ctx context.Context, queries *store.Queries, entryID string) (*entryEdit, error) {
	row, err := queries.WriteEntry(ctx, entryID)
	if err != nil {
		return nil, fmt.Errorf("load entry %s: %w", entryID, err)
	}
	amount, err := decimal.NewFromString(row.Amount)
	if err != nil {
		return nil, fmt.Errorf("entry %s amount: %w", entryID, err)
	}
	locked, err := readLockedAttributes(row.LockedAttributes)
	if err != nil {
		return nil, fmt.Errorf("entry %s: %w", entryID, err)
	}
	date := pgDate(row.Date)
	return &entryEdit{
		id: row.ID, accountID: row.AccountID, transactionID: deref(row.TransactionID), parentEntryID: row.ParentEntryID,
		name: row.Name, date: date, dateBefore: date, amount: amount, notes: row.Notes, excluded: row.Excluded,
		userModified: row.UserModified, importLocked: row.ImportLocked, locked: locked,
	}, nil
}

// applyFields assigns the entry's own fields and returns those that changed.
func (e *entryEdit) applyFields(changes fieldChanges) []string {
	changed := []string{}
	for _, field := range changes.fields {
		value := changes.values[field]
		switch field {
		case "name":
			if v := value.(string); v != e.name {
				e.name = v
				changed = append(changed, field)
			}
		case "date":
			if v := value.(Date); v.String() != e.date.String() {
				e.date = v
				changed = append(changed, field)
			}
		case "amount":
			if v := value.(decimal.Decimal); !v.Equal(e.amount) {
				e.amount = v
				changed = append(changed, field)
			}
		case "notes":
			if v := value.(string); e.notes == nil || *e.notes != v {
				e.notes = &v
				changed = append(changed, field)
			}
		case "excluded":
			if v := value.(bool); v != e.excluded {
				e.excluded = v
				changed = append(changed, field)
			}
		}
	}
	return changed
}

// validate is the entry's validations that a user's edit can fail: the
// date must be after Entry.min_supported_date.
func (e *entryEdit) validate(location *time.Location) error {
	minDate := today(location).addMonths(-30 * 12)
	if !e.date.After(minDate.Time) {
		return entryValidationError{fmt.Sprintf(minDateMessage, minDate)}
	}
	return nil
}

func (e *entryEdit) lockFields(fields []string, stamp string) error {
	for _, field := range fields {
		if err := e.locked.lock(field, stamp); err != nil {
			return fmt.Errorf("entry %s: %w", e.id, err)
		}
		e.written = true
	}
	return nil
}

// Entry#mark_user_modified!
func (e *entryEdit) markUserModified() {
	if !e.userModified {
		e.userModified = true
		e.written = true
	}
}

func (e *entryEdit) save(ctx context.Context, queries *store.Queries, now time.Time) error {
	if !e.written {
		return nil
	}
	locked, err := e.locked.column()
	if err != nil {
		return err
	}
	var amount pgtype.Numeric
	if err := amount.Scan(e.amount.String()); err != nil {
		return fmt.Errorf("entry %s amount: %w", e.id, err)
	}
	err = queries.SaveEntryEdit(ctx, store.SaveEntryEditParams{
		ID: e.id, Name: e.name, Date: e.date.pg(), Amount: amount, Notes: e.notes, Excluded: e.excluded,
		UserModified: e.userModified, ImportLocked: e.importLocked, LockedAttributes: locked, UpdatedAt: pgTimestamp(now),
	})
	if err != nil {
		return fmt.Errorf("save entry %s: %w", e.id, err)
	}
	return nil
}

// transactionEdit is the entry's transaction being saved.
type transactionEdit struct {
	id                     string
	categoryID, merchantID *string
	kind                   string
	locked                 lockedAttributes
	// autoExcludedMark is whether extra holds Entry::AUTO_EXCLUDED_PENDING_KEY.
	autoExcludedMark bool
	written          bool
}

// Transaction#lock!
func lockTransactionEdit(ctx context.Context, queries *store.Queries, transactionID string) (*transactionEdit, error) {
	row, err := queries.LockWriteTransaction(ctx, transactionID)
	if err != nil {
		return nil, fmt.Errorf("lock transaction %s: %w", transactionID, err)
	}
	locked, err := readLockedAttributes(row.LockedAttributes)
	if err != nil {
		return nil, fmt.Errorf("transaction %s: %w", transactionID, err)
	}
	return &transactionEdit{
		id: row.ID, categoryID: row.CategoryID, merchantID: row.MerchantID, kind: row.Kind, locked: locked,
		autoExcludedMark: row.AutoExcludedMark,
	}, nil
}

// applyFields assigns the transaction's fields of the changes (one_time as
// its kind) and returns those that changed, by column name.
func (t *transactionEdit) applyFields(changes fieldChanges) []string {
	changed := []string{}
	for _, field := range changes.fields {
		switch field {
		case "category_id":
			if value := changes.values[field].(*string); !sameID(value, t.categoryID) {
				t.categoryID = value
				changed = append(changed, field)
			}
		case "merchant_id":
			if value := changes.values[field].(*string); !sameID(value, t.merchantID) {
				t.merchantID = value
				changed = append(changed, field)
			}
		case "one_time":
			kind := "standard"
			if changes.values[field].(bool) {
				kind = "one_time"
			}
			if kind != t.kind {
				t.kind = kind
				changed = append(changed, "kind")
			}
		}
	}
	if len(changed) > 0 {
		t.written = true
	}
	return changed
}

func sameID(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return strings.EqualFold(*a, *b)
}

func (t *transactionEdit) lockFields(fields []string, stamp string) error {
	for _, field := range fields {
		if err := t.locked.lock(field, stamp); err != nil {
			return fmt.Errorf("transaction %s: %w", t.id, err)
		}
		t.written = true
	}
	return nil
}

func (t *transactionEdit) save(ctx context.Context, queries *store.Queries, now time.Time) error {
	if !t.written {
		return nil
	}
	locked, err := t.locked.column()
	if err != nil {
		return err
	}
	err = queries.SaveTransactionEdit(ctx, store.SaveTransactionEditParams{
		ID: t.id, CategoryID: t.categoryID, MerchantID: t.merchantID, Kind: t.kind, LockedAttributes: locked, UpdatedAt: pgTimestamp(now),
	})
	if err != nil {
		return fmt.Errorf("save transaction %s: %w", t.id, err)
	}
	return nil
}

// afterTransactionSave runs Transaction's after_save callbacks for the
// changed columns, and record_category_usage!, which every edit path calls.
func afterTransactionSave(ctx context.Context, queries *store.Queries, current *Current, t *transactionEdit, changed []string, now time.Time) error {
	if slices.Contains(changed, "merchant_id") && t.merchantID != nil {
		err := queries.ClearMerchantUnlinkedAssociation(ctx, store.ClearMerchantUnlinkedAssociationParams{FamilyID: current.Family.ID, MerchantID: *t.merchantID})
		if err != nil {
			return fmt.Errorf("clear merchant association: %w", err)
		}
	}
	if !slices.Contains(changed, "category_id") {
		return nil
	}
	if err := queries.SupersedeAutomaticCategoryClaims(ctx, t.id); err != nil {
		return fmt.Errorf("supersede category claims of %s: %w", t.id, err)
	}
	if t.categoryID == nil {
		return nil
	}
	if err := queries.TouchCategoryLastUsed(ctx, store.TouchCategoryLastUsedParams{ID: *t.categoryID, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("record category usage: %w", err)
	}
	return nil
}

// replaceTags is Transaction#tag_ids= with ids that are the family's tags:
// taggings of other tags go, missing ones are added, each stamped when it is
// inserted, as Rails does. It returns the tags the transaction has afterwards.
func replaceTags(ctx context.Context, queries *store.Queries, current *Current, transactionID string, wanted []string) ([]string, error) {
	cast := []string{}
	for _, id := range wanted {
		if uuid, ok := railsUUID(id); ok && !slices.Contains(cast, uuid) {
			cast = append(cast, uuid)
		}
	}
	final, err := queries.FamilyTagIDs(ctx, store.FamilyTagIDsParams{FamilyID: current.Family.ID, Ids: cast})
	if err != nil {
		return nil, fmt.Errorf("family tags: %w", err)
	}
	existing, err := queries.TransactionTaggedIDs(ctx, &transactionID)
	if err != nil {
		return nil, fmt.Errorf("tags of %s: %w", transactionID, err)
	}
	removed := []string{}
	for _, id := range existing {
		if !slices.Contains(final, id) {
			removed = append(removed, id)
		}
	}
	if len(removed) > 0 {
		err := queries.DeleteTransactionTaggings(ctx, store.DeleteTransactionTaggingsParams{TransactionID: &transactionID, TagIds: removed})
		if err != nil {
			return nil, fmt.Errorf("remove tags of %s: %w", transactionID, err)
		}
	}
	for _, id := range final {
		if slices.Contains(existing, id) {
			continue
		}
		insertedAt := pgTimestamp(time.Now())
		err := queries.InsertTransactionTagging(ctx, store.InsertTransactionTaggingParams{TagID: id, TransactionID: &transactionID, Now: insertedAt})
		if err != nil {
			return nil, fmt.Errorf("tag %s: %w", transactionID, err)
		}
	}
	return final, nil
}

// mergedTagIDs is Transaction#merge_tag_changes!: what the picker added and
// removed, applied to the tags the transaction has now.
func mergedTagIDs(existing, selected, previous []string) []string {
	removed := difference(previous, selected)
	wanted := difference(existing, removed)
	for _, id := range difference(selected, previous) {
		if !slices.Contains(wanted, id) {
			wanted = append(wanted, id)
		}
	}
	return wanted
}

func difference(a, b []string) []string {
	result := []string{}
	for _, item := range a {
		if !slices.Contains(b, item) {
			result = append(result, item)
		}
	}
	return result
}

// toSentence is Array#to_sentence in English.
func toSentence(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	case 2:
		return words[0] + " and " + words[1]
	default:
		return strings.Join(words[:len(words)-1], ", ") + ", and " + words[len(words)-1]
	}
}

func lockStamp(now time.Time, location *time.Location) string {
	return railsTime(now, location)
}
