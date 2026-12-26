// Package categorize is Family::Categorizable and Family::AutoCategorizer:
// what CategorizeTransactionsJob and AutoCategorizeJob do, with the same
// rows, provenance (data_enrichments), locks and debug log entries as
// Rails, and Provider::Openai's requests to an OpenAI-compatible server.
package categorize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

// DB is a connection or transaction.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Transaction kinds (Transaction::TRANSFER_KINDS and
// UNCATEGORIZED_EXCLUDED_KINDS).
var (
	transferKinds      = []string{"funds_movement", "cc_payment", "loan_payment"}
	uncategorizedKinds = []string{"funds_movement", "cc_payment"}
)

type entry struct {
	id        string
	accountID string
	name      string
	notes     *string
	amount    decimal.Decimal
	currency  string
}

// classification is Entry#classification.
func (e entry) classification() string {
	if e.amount.IsNegative() {
		return "income"
	}
	return "expense"
}

// transaction is a Transaction with its entry and merchant name preloaded.
type transaction struct {
	id           string
	categoryID   *string
	merchantID   *string
	kind         string
	locked       orderedObject
	merchantName *string
	entry        entry
}

// lockedAttr is Enrichable#locked?: the attribute's lock value is present.
func (t *transaction) lockedAttr(attr string) bool {
	value, _ := t.locked.get(attr)
	return rubyPresent(value)
}

// ErrFamilyNotFound is Active Job's DeserializationError for the family
// argument: ApplicationJob discards the job.
var ErrFamilyNotFound = errors.New("the job's family no longer exists")

type family struct {
	id       string
	settings BayesSettings
}

func loadFamily(ctx context.Context, db DB, familyID string) (*family, error) {
	var raw []byte
	err := db.QueryRow(ctx, `SELECT bayes_settings::text FROM families WHERE id = $1`, familyID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrFamilyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load family %s: %w", familyID, err)
	}
	settings, err := ParseBayesSettings(raw)
	if err != nil {
		return nil, HandOff{Reason: err.Error()}
	}
	return &family{id: familyID, settings: settings}, nil
}

// HandOff is a job Go leaves to Rails: it is enqueued to Sidekiq as it is,
// before Go has written anything.
type HandOff struct{ Reason string }

func (h HandOff) Error() string { return "handed to Rails: " + h.Reason }

// The joins of family.transactions.visible.with_entry merged with
// Entry.excluding_split_parents (Family::Categorizable#categorizable_transactions).
const categorizableFrom = `FROM "transactions" INNER JOIN "entries" ON "transactions"."id" = "entries"."entryable_id"
	INNER JOIN "accounts" ON "entries"."account_id" = "accounts"."id"
	INNER JOIN "entries" "entries_transactions" ON "entries_transactions"."entryable_type" = 'Transaction' AND "entries_transactions"."entryable_id" = "transactions"."id"
	INNER JOIN "accounts" "accounts_entries" ON "accounts_entries"."id" = "entries"."account_id"
	WHERE "accounts"."family_id" = $1 AND "entries"."entryable_type" = 'Transaction'
	AND "accounts"."status" IN ('draft','active') AND (NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = entries.id))`

// family.transactions: through the family's accounts.
const familyTransactionsFrom = `FROM "transactions" INNER JOIN "entries" ON "transactions"."id" = "entries"."entryable_id"
	INNER JOIN "accounts" ON "entries"."account_id" = "accounts"."id"
	WHERE "accounts"."family_id" = $1 AND "entries"."entryable_type" = 'Transaction'`

func notLocked(attr string) string {
	return `NOT ((transactions.locked_attributes ?| array['` + attr + `']))`
}

func kindNotIn(kinds []string) string {
	return `"transactions"."kind" NOT IN ('` + strings.Join(kinds, "','") + `')`
}

func queryIDs(ctx context.Context, db DB, sql string, args ...any) ([]string, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// loadTransactions reads the transactions with their entries and
// merchants' names, in the order of ids.
func loadTransactions(ctx context.Context, db DB, ids []string) ([]*transaction, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `SELECT t.id::text, t.category_id::text, t.merchant_id::text, t.kind, t.locked_attributes::text,
		m.name, e.id::text, e.account_id::text, e.name, e.notes, e.amount::text, e.currency
		FROM transactions t
		JOIN LATERAL (SELECT * FROM entries WHERE entries.entryable_type = 'Transaction' AND entries.entryable_id = t.id LIMIT 1) e ON true
		LEFT JOIN merchants m ON m.id = t.merchant_id
		WHERE t.id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("load transactions: %w", err)
	}
	defer rows.Close()
	byID := map[string]*transaction{}
	for rows.Next() {
		t := &transaction{}
		var locked *string
		var amount string
		err := rows.Scan(&t.id, &t.categoryID, &t.merchantID, &t.kind, &locked, &t.merchantName,
			&t.entry.id, &t.entry.accountID, &t.entry.name, &t.entry.notes, &amount, &t.entry.currency)
		if err != nil {
			return nil, fmt.Errorf("load transactions: %w", err)
		}
		if t.entry.amount, err = decimal.NewFromString(amount); err != nil {
			return nil, fmt.Errorf("transaction %s amount: %w", t.id, err)
		}
		if t.locked, err = parseLocked(locked); err != nil {
			return nil, fmt.Errorf("transaction %s locked_attributes: %w", t.id, err)
		}
		byID[t.id] = t
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load transactions: %w", err)
	}
	out := make([]*transaction, 0, len(ids))
	for _, id := range ids {
		if t, ok := byID[id]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func parseLocked(text *string) (orderedObject, error) {
	if text == nil {
		return orderedObject{}, nil
	}
	value, err := parseRubyJSON(*text)
	if err != nil {
		return nil, err
	}
	object, ok := value.(orderedObject)
	if !ok {
		return orderedObject{}, nil
	}
	return object, nil
}

// graceCutoff is n.days.ago in the job's zone, as the UTC timestamp Rails
// binds it as.
func graceCutoff(now time.Time, location *time.Location, days int64) time.Time {
	return now.In(location).AddDate(0, 0, -int(days)).UTC()
}

func jsonText(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(data)
}
