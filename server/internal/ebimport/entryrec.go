package ebimport

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// The Entry and Transaction records the import changes, with ActiveRecord's
// dirty tracking: a save writes the attributes that changed since the record
// was loaded or last saved.

// autoExcludedPendingKey is Entry::AUTO_EXCLUDED_PENDING_KEY.
const autoExcludedPendingKey = "auto_excluded_stale_pending"

type entryCols struct {
	ExternalID *string
	Source     *string
	Date       *Date
	Name       *string
	Amount     *decimal.Decimal
	Currency   *string
	Notes      *string
	Excluded   bool
}

type entryRec struct {
	ID            string
	persisted     bool
	AccountID     string
	UserModified  bool
	ImportLocked  bool
	Locked        *Object
	EntryableType string
	EntryableID   *string
	ParentEntryID *string
	CreatedAt     time.Time
	entryCols
	orig             entryCols
	excludedAssigned bool
	tx               *txRec
}

type txCols struct {
	Extra                  *Object
	Kind                   string
	MerchantID             *string
	CategoryID             *string
	ProviderEntryReference *string
}

type txRec struct {
	ID        string
	persisted bool
	Locked    *Object
	txCols
	orig txCols
}

func (e *entryRec) isTransaction() bool { return e.EntryableType == "Transaction" && e.tx != nil }

func (e *entryRec) locked(attr string) bool { return present(e.Locked.Get(attr)) }

func (t *txRec) locked(attr string) bool { return present(t.Locked.Get(attr)) }

// pending is Transaction#pending?.
func (t *txRec) pending() bool { return pendingExtra(t.Extra) }

// autoExcludedPending is Entry#auto_excluded_pending?.
func (e *entryRec) autoExcludedPending() bool {
	return e.Excluded && e.isTransaction() && e.tx.Extra.Get(autoExcludedPendingKey) == true
}

func (e *entryRec) protectedFromSync() bool { return e.Excluded || e.UserModified || e.ImportLocked }

// skipReason is determine_skip_reason.
func (e *entryRec) skipReason() string {
	switch {
	case e.Excluded:
		return "excluded"
	case e.UserModified:
		return "user_modified"
	case e.ImportLocked:
		return "import_locked"
	}
	return ""
}

func (e *entryRec) setExcluded(value bool) {
	e.Excluded = value
	e.excludedAssigned = true
}

// pendingExtra is Transaction.pending_extra?.
func pendingExtra(extra *Object) bool {
	if extra == nil {
		return false
	}
	provider, ok := extra.Get("enable_banking").(*Object)
	return ok && booleanCast(provider.Get("pending"))
}

// booleanCast is ActiveModel::Type::Boolean#cast as a condition.
func booleanCast(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		switch v {
		case "", "0", "f", "F", "false", "FALSE", "off", "OFF":
			return false
		}
		return true
	case Number:
		return !(!v.Float && v.Text == "0")
	}
	return true
}

const entryRecColumns = `e.id, e.account_id, e.external_id, e.source, e.date, e.name, e.amount::text, e.currency, e.notes,
	e.excluded, e.user_modified, e.import_locked, e.locked_attributes::text, e.entryable_type, e.entryable_id,
	e.parent_entry_id, e.created_at,
	t.id, t.extra::text, t.kind, t.merchant_id, t.category_id, t.provider_entry_reference, t.locked_attributes::text`

const entryRecJoin = ` FROM entries e LEFT JOIN transactions t ON e.entryable_type = 'Transaction' AND t.id = e.entryable_id`

func scanEntryRec(row pgx.Row) (*entryRec, error) {
	e := &entryRec{persisted: true}
	var date *time.Time
	var amount, locked, txID, extra, kind, txLocked *string
	t := &txRec{persisted: true}
	err := row.Scan(&e.ID, &e.AccountID, &e.ExternalID, &e.Source, &date, &e.Name, &amount, &e.Currency, &e.Notes,
		&e.Excluded, &e.UserModified, &e.ImportLocked, &locked, &e.EntryableType, &e.EntryableID,
		&e.ParentEntryID, &e.CreatedAt,
		&txID, &extra, &kind, &t.MerchantID, &t.CategoryID, &t.ProviderEntryReference, &txLocked)
	if err != nil {
		return nil, err
	}
	if date != nil {
		e.Date = datePtr(newDate(*date))
	}
	if e.Amount, err = decimalText(amount); err != nil {
		return nil, err
	}
	if e.Locked, err = objectColumn(locked); err != nil {
		return nil, err
	}
	if txID != nil {
		t.ID = *txID
		t.Kind = deref(kind)
		if t.Extra, err = objectColumn(extra); err != nil {
			return nil, err
		}
		if t.Locked, err = objectColumn(txLocked); err != nil {
			return nil, err
		}
		t.orig = t.txCols
		t.orig.Extra = t.Extra.Clone()
		e.tx = t
	}
	e.orig = e.entryCols
	return e, nil
}

// loadEntries reads entries (with their transactions) matching where.
func loadEntries(ctx context.Context, db conn, where string, args ...any) ([]*entryRec, error) {
	rows, err := db.Query(ctx, `SELECT `+entryRecColumns+entryRecJoin+` WHERE `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("load entries: %w", err)
	}
	defer rows.Close()
	var out []*entryRec
	for rows.Next() {
		e, err := scanEntryRec(rows)
		if err != nil {
			return nil, fmt.Errorf("load entries: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func loadEntry(ctx context.Context, db conn, where string, args ...any) (*entryRec, error) {
	entries, err := loadEntries(ctx, db, where+` LIMIT 1`, args...)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	return entries[0], nil
}

// newTransactionEntry is account.entries.new with Transaction.new.
func newTransactionEntry(accountID string) *entryRec {
	return &entryRec{
		AccountID:     accountID,
		Locked:        NewObject(),
		EntryableType: "Transaction",
		tx:            &txRec{Locked: NewObject(), txCols: txCols{Extra: NewObject(), Kind: "standard"}},
	}
}

func (t *txRec) changes() changes {
	c := changes{}
	if !rubyEqual(t.Extra, t.orig.Extra) {
		c.set("extra", jsonArg(t.Extra))
	}
	if t.Kind != t.orig.Kind {
		c.set("kind", t.Kind)
	}
	if !equalPtr(t.MerchantID, t.orig.MerchantID) {
		c.set("merchant_id", t.MerchantID)
	}
	if !equalPtr(t.CategoryID, t.orig.CategoryID) {
		c.set("category_id", t.CategoryID)
	}
	if !equalPtr(t.ProviderEntryReference, t.orig.ProviderEntryReference) {
		c.set("provider_entry_reference", t.ProviderEntryReference)
	}
	return c
}

func (t *txRec) changed() bool { c := t.changes(); return !c.empty() }

// saveTx is transaction.save: insert, or update what changed; then
// Transaction's after_save callbacks and has_one :entry, touch: true.
func (r *run) saveTx(ctx context.Context, db conn, e *entryRec) error {
	t := e.tx
	now := r.now()
	merchantChanged := !equalPtr(t.MerchantID, t.orig.MerchantID)
	if !t.persisted {
		extra := t.Extra
		if extra == nil {
			extra = NewObject()
		}
		err := db.QueryRow(ctx, `INSERT INTO transactions (extra, kind, merchant_id, category_id, provider_entry_reference, locked_attributes, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7) RETURNING id`,
			jsonArg(extra), t.Kind, t.MerchantID, t.CategoryID, t.ProviderEntryReference, jsonArg(t.Locked), now).Scan(&t.ID)
		if err != nil {
			return fmt.Errorf("insert transaction: %w", err)
		}
		t.persisted = true
		e.EntryableID = &t.ID
	} else {
		c := t.changes()
		if c.empty() {
			return nil
		}
		if err := c.update(ctx, db, "transactions", t.ID, now); err != nil {
			return err
		}
		if e.persisted {
			if _, err := db.Exec(ctx, `UPDATE entries SET updated_at = $2 WHERE id = $1`, e.ID, r.now()); err != nil {
				return fmt.Errorf("touch entry: %w", err)
			}
		}
	}
	t.orig = t.txCols
	t.orig.Extra = t.Extra.Clone()
	if merchantChanged && t.MerchantID != nil {
		if err := r.clearMerchantUnlinkedAssociation(ctx, db, e); err != nil {
			return err
		}
	}
	return nil
}

// clearMerchantUnlinkedAssociation is Transaction#clear_merchant_unlinked_association.
func (r *run) clearMerchantUnlinkedAssociation(ctx context.Context, db conn, e *entryRec) error {
	var merchantType string
	err := db.QueryRow(ctx, `SELECT type FROM merchants WHERE id = $1`, *e.tx.MerchantID).Scan(&merchantType)
	if isNoRows(err) || merchantType != "ProviderMerchant" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("merchant type: %w", err)
	}
	_, err = db.Exec(ctx, `DELETE FROM family_merchant_associations WHERE family_id = (SELECT family_id FROM accounts WHERE id = $1) AND merchant_id = $2`,
		e.AccountID, *e.tx.MerchantID)
	if err != nil {
		return fmt.Errorf("clear merchant association: %w", err)
	}
	return nil
}

func (e *entryRec) changes() changes {
	c := changes{}
	if !equalPtr(e.ExternalID, e.orig.ExternalID) {
		c.set("external_id", e.ExternalID)
	}
	if !equalPtr(e.Source, e.orig.Source) {
		c.set("source", e.Source)
	}
	if !equalDates(e.Date, e.orig.Date) {
		c.set("date", dateArg(e.Date))
	}
	if !equalPtr(e.Name, e.orig.Name) {
		c.set("name", e.Name)
	}
	if !equalDecimals(e.Amount, e.orig.Amount) {
		c.set("amount", decimalArg(e.Amount))
	}
	if !equalPtr(e.Currency, e.orig.Currency) {
		c.set("currency", e.Currency)
	}
	if !equalPtr(e.Notes, e.orig.Notes) {
		c.set("notes", e.Notes)
	}
	if e.Excluded != e.orig.Excluded {
		c.set("excluded", e.Excluded)
	}
	return c
}

func equalDates(a, b *Date) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.equal(*b)
}

func (e *entryRec) setAmount(amount decimal.Decimal) {
	e.Amount = ptr(roundScale(amount, 4))
}

// validate is Entry's validations that can fail here.
func (r *run) validateEntry(ctx context.Context, db conn, e *entryRec) error {
	var messages []string
	if e.Date == nil {
		messages = append(messages, "Date can't be blank")
	}
	if e.Name == nil || blankString(*e.Name) {
		messages = append(messages, "Name can't be blank")
	}
	if e.Amount == nil {
		messages = append(messages, "Amount can't be blank")
	}
	if e.Currency == nil || blankString(*e.Currency) {
		messages = append(messages, "Currency can't be blank")
	}
	if e.Date != nil {
		minDate := Date{r.today().AddDate(-30, 0, 0)}
		if !e.Date.after(minDate) {
			messages = append(messages, "Date must be greater than "+minDate.String())
		}
	}
	if e.ExternalID != nil && present(*e.ExternalID) && e.Source != nil && present(*e.Source) {
		var taken bool
		var self any
		if e.persisted {
			self = e.ID
		}
		err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE external_id = $1 AND account_id = $2 AND source = $3
			AND ($4::uuid IS NULL OR id <> $4::uuid))`, *e.ExternalID, e.AccountID, *e.Source, self).Scan(&taken)
		if err != nil {
			return fmt.Errorf("check external id: %w", err)
		}
		if taken {
			messages = append(messages, "External has already been taken")
		}
	}
	if len(messages) > 0 {
		return &validationError{messages: messages}
	}
	return nil
}

// saveEntry is entry.save!: validations, the transaction autosaved first,
// clear_auto_excluded_pending_mark when excluded was assigned, then the
// entry's own insert or update.
func (r *run) saveEntry(ctx context.Context, db conn, e *entryRec) error {
	if err := r.validateEntry(ctx, db, e); err != nil {
		return err
	}
	if e.tx != nil && (!e.tx.persisted || e.tx.changed()) {
		if err := r.saveTx(ctx, db, e); err != nil {
			return err
		}
	}
	if e.excludedAssigned {
		if err := r.clearAutoExcludedPendingMark(ctx, db, e); err != nil {
			return err
		}
	}
	now := r.now()
	if !e.persisted {
		err := db.QueryRow(ctx, `INSERT INTO entries (account_id, external_id, source, date, name, amount, currency, notes, excluded,
			entryable_type, entryable_id, locked_attributes, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13) RETURNING id, created_at`,
			e.AccountID, e.ExternalID, e.Source, dateArg(e.Date), e.Name, decimalArg(e.Amount), e.Currency, e.Notes, e.Excluded,
			e.EntryableType, e.EntryableID, jsonArg(e.Locked), now).Scan(&e.ID, &e.CreatedAt)
		if err != nil {
			return fmt.Errorf("insert entry: %w", err)
		}
		e.persisted = true
	} else {
		c := e.changes()
		if err := c.update(ctx, db, "entries", e.ID, now); err != nil {
			return err
		}
	}
	e.orig = e.entryCols
	e.excludedAssigned = false
	return nil
}

// clearAutoExcludedPendingMark is Entry#clear_auto_excluded_pending_mark.
func (r *run) clearAutoExcludedPendingMark(ctx context.Context, db conn, e *entryRec) error {
	if e.EntryableType != "Transaction" || e.EntryableID == nil {
		return nil
	}
	_, err := db.Exec(ctx, `UPDATE transactions SET extra = extra - $2::text WHERE id = $1 AND transactions.extra ->> $2::text IS NOT NULL`,
		*e.EntryableID, autoExcludedPendingKey)
	if err != nil {
		return fmt.Errorf("clear auto-excluded mark: %w", err)
	}
	if e.tx != nil && e.tx.Extra.Has(autoExcludedPendingKey) {
		e.tx.Extra = e.tx.Extra.Except(autoExcludedPendingKey)
		e.tx.orig.Extra = e.tx.orig.Extra.Except(autoExcludedPendingKey)
	}
	return nil
}

// logEnrichment is Enrichable#log_enrichment: DataEnrichment.find_or_create_by,
// then value and metadata ({}) saved.
func (r *run) logEnrichment(ctx context.Context, db conn, enrichableType, enrichableID, attribute string, value any) error {
	var id string
	var current, metadata *string
	err := db.QueryRow(ctx, `SELECT id, value::text, metadata::text FROM data_enrichments
		WHERE enrichable_type = $1 AND enrichable_id = $2 AND attribute_name = $3 AND source = 'enable_banking' LIMIT 1`,
		enrichableType, enrichableID, attribute).Scan(&id, &current, &metadata)
	if isNoRows(err) {
		now := r.now()
		err = db.QueryRow(ctx, `INSERT INTO data_enrichments (enrichable_type, enrichable_id, attribute_name, source, created_at, updated_at)
			VALUES ($1, $2, $3, 'enable_banking', $4, $4) RETURNING id`, enrichableType, enrichableID, attribute, now).Scan(&id)
	}
	if err != nil {
		return fmt.Errorf("data enrichment: %w", err)
	}
	currentValue, err := parseJSONText(current)
	if err != nil {
		return err
	}
	currentMetadata, err := parseJSONText(metadata)
	if err != nil {
		return err
	}
	c := changes{}
	if current == nil || !rubyEqual(currentValue, value) {
		c.set("value", jsonArg(value))
	}
	if metadata == nil || !rubyEqual(currentMetadata, NewObject()) {
		c.set("metadata", "{}")
	}
	return c.update(ctx, db, "data_enrichments", id, r.now())
}

// deepMerge is Hash#deep_merge.
func deepMerge(base, other *Object) *Object {
	out := NewObject()
	if base != nil {
		out = base.Clone()
	}
	if other == nil {
		return out
	}
	for _, key := range other.Keys() {
		incoming := other.Get(key)
		existing, ok := out.Get(key).(*Object)
		incomingObject, incomingOK := incoming.(*Object)
		if out.Has(key) && ok && incomingOK {
			out.Set(key, deepMerge(existing, incomingObject))
		} else {
			out.Set(key, cloneValue(incoming))
		}
	}
	return out
}
