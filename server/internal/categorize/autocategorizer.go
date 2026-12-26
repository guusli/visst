package categorize

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// autoCategorizerInstructions is Family::AutoCategorizer::INSTRUCTIONS.
const autoCategorizerInstructions = `You categorize transactions for a personal finance app. You get the user's categories and a
list of transactions, both as JSON.

- Return one result per transaction, matched by transaction_id.
- Use a category_name exactly as given. Prefer a subcategory over its parent.
- Match expenses to expense categories and income to income categories.
- Return null when you're less than 60% confident, or when the description is generic (a card
  terminal, a bank transfer, a cash withdrawal). A missing category is better than a wrong one.
- Payment processors such as "SQ *", "PAYPAL *" or "KLARNA*" are prefixes: go by the merchant
  after them.

Answer with only this JSON, without explanation:
{"categorizations": [{"transaction_id": "...", "category_name": "..."}]}
`

// AutoCategorizeResult is what AutoCategorizeJob leaves to the caller:
// AutoCategorizeJob.perform_later(family, Rest) when Rest is not empty.
type AutoCategorizeResult struct {
	Rest []string
}

// AutoCategorize is AutoCategorizeJob#perform: the first items_per_call
// transactions go to the AI (Family::AutoCategorizer#auto_categorize), the
// rest to a job of their own once that succeeded. A *ProviderError is the
// provider's failure; a HandOff comes before any request or write.
func AutoCategorize(ctx context.Context, db DB, env Env, job Job, transactionIDs []string) (AutoCategorizeResult, error) {
	if _, err := loadFamilyRow(ctx, db, job.FamilyID); err != nil {
		return AutoCategorizeResult{}, err
	}
	config, err := loadProviderConfig(ctx, db, env)
	if err != nil {
		return AutoCategorizeResult{}, err
	}
	split := min(int64(len(transactionIDs)), config.itemsPerCall)
	batch, rest := transactionIDs[:split], transactionIDs[split:]
	w := &writer{familyID: job.FamilyID, location: job.Location, now: env.now}
	if err := autoCategorizeBatch(ctx, db, env, w, config, batch); err != nil {
		return AutoCategorizeResult{}, err
	}
	return AutoCategorizeResult{Rest: rest}, nil
}

// loadFamilyRow checks the family argument still exists.
func loadFamilyRow(ctx context.Context, db DB, familyID string) (bool, error) {
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM families WHERE id = $1)`, familyID).Scan(&exists); err != nil {
		return false, fmt.Errorf("load family %s: %w", familyID, err)
	}
	if !exists {
		return false, ErrFamilyNotFound
	}
	return true, nil
}

type category struct {
	id         string
	name       string
	parentName *string
}

func autoCategorizeBatch(ctx context.Context, db DB, env Env, w *writer, config *providerConfig, ids []string) error {
	transactions, err := categorizableForAI(ctx, db, w.familyID, ids, nil, false)
	if err != nil {
		return err
	}
	if len(transactions) == 0 {
		return nil
	}
	categories, err := familyCategories(ctx, db, w.familyID)
	if err != nil || len(categories) == 0 {
		return err
	}
	if !config.configured() {
		return nil
	}
	client := newOpenAIClient(config, env.CheckRequest)
	answer, err := client.completeJSON(ctx, autoCategorizerInstructions, string(asJSON(aiInput(categories, transactions))),
		aiSchema(categories, transactions), "transaction_categories")
	if err != nil {
		return err
	}
	decisions := decisionsFrom(answer, categories)
	var categorized []string
	_, err = w.inTransaction(ctx, db, func(tx DB) (bool, error) {
		categorized, err = applyDecisions(ctx, tx, w, ids, decisions)
		return true, err
	})
	if err != nil {
		return err
	}
	return w.debugLog(ctx, db, "info", fmt.Sprintf("AI categorized %d of %d transactions", len(categorized), len(transactions)),
		"Family::AutoCategorizer", []member{{"model", config.model()}, {"categorized_transaction_ids", stringList(categorized)}})
}

func stringList(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// categorizableForAI is AutoCategorizer#categorizable, optionally limited
// to keys and locked FOR UPDATE; in the database's own order, as Rails
// reads it.
func categorizableForAI(ctx context.Context, db DB, familyID string, ids, keys []string, lock bool) ([]*transaction, error) {
	sql := `SELECT "transactions"."id"::text FROM "transactions" INNER JOIN "entries" ON "transactions"."id" = "entries"."entryable_id"
		INNER JOIN "accounts" ON "entries"."account_id" = "accounts"."id"
		INNER JOIN "entries" "entries_transactions" ON "entries_transactions"."entryable_type" = 'Transaction' AND "entries_transactions"."entryable_id" = "transactions"."id"
		WHERE "accounts"."family_id" = $1 AND "entries"."entryable_type" = 'Transaction' AND "transactions"."id" = ANY($2::uuid[])
		AND "transactions"."category_id" IS NULL AND "entries"."excluded" = FALSE AND ` + kindNotIn(uncategorizedKinds) + `
		AND ` + notLocked("category_id")
	args := []any{familyID, castUUIDs(ids)}
	if keys != nil {
		sql += ` AND "transactions"."id" = ANY($3::uuid[])`
		args = append(args, castUUIDs(keys))
	}
	if lock {
		sql += ` FOR UPDATE`
	}
	found, err := queryIDs(ctx, db, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("transactions to categorize: %w", err)
	}
	return loadTransactions(ctx, db, found)
}

// castUUIDs keeps the values Active Record's uuid type accepts; Postgres
// reads their other forms.
func castUUIDs(values []string) []string {
	out := []string{}
	for _, value := range values {
		if railsUUID.MatchString(value) {
			out = append(out, value)
		}
	}
	return out
}

// familyCategories is family.categories.includes(:parent), in the
// database's order.
func familyCategories(ctx context.Context, db DB, familyID string) ([]category, error) {
	rows, err := db.Query(ctx, `SELECT "categories"."id"::text, "categories"."name", parent.name FROM "categories"
		LEFT JOIN LATERAL (SELECT p.name FROM categories p WHERE p.id = "categories"."parent_id" LIMIT 1) parent ON true
		WHERE "categories"."family_id" = $1`, familyID)
	if err != nil {
		return nil, fmt.Errorf("categories: %w", err)
	}
	defer rows.Close()
	var categories []category
	for rows.Next() {
		var c category
		if err := rows.Scan(&c.id, &c.name, &c.parentName); err != nil {
			return nil, fmt.Errorf("categories: %w", err)
		}
		categories = append(categories, c)
	}
	return categories, rows.Err()
}

func aiInput(categories []category, transactions []*transaction) []member {
	categoryList := make([]any, len(categories))
	for i, c := range categories {
		item := []member{{"name", c.name}}
		if c.parentName != nil {
			item = append(item, member{"parent", *c.parentName})
		}
		categoryList[i] = item
	}
	transactionList := make([]any, len(transactions))
	for i, t := range transactions {
		var parts []string
		for _, part := range []*string{&t.entry.name, t.entry.notes} {
			if part != nil && !rubyBlank(*part) {
				parts = append(parts, *part)
			}
		}
		item := []member{
			{"transaction_id", t.id},
			{"amount", bigDecimalString(t.entry.amount.Abs().String())},
			{"currency", t.entry.currency},
			{"type", t.entry.classification()},
			{"description", strings.Join(parts, " ")},
		}
		if t.merchantName != nil {
			item = append(item, member{"merchant", *t.merchantName})
		}
		transactionList[i] = item
	}
	return []member{{"categories", categoryList}, {"transactions", transactionList}}
}

// bigDecimalString is BigDecimal#to_s as ActiveSupport makes it ("F"):
// plain digits, at least one after the point.
func bigDecimalString(text string) string {
	if !strings.Contains(text, ".") {
		return text + ".0"
	}
	return text
}

func aiSchema(categories []category, transactions []*transaction) []member {
	ids := make([]any, len(transactions))
	for i, t := range transactions {
		ids[i] = t.id
	}
	var names []any
	seen := map[string]bool{}
	for _, c := range categories {
		if !seen[c.name] {
			seen[c.name] = true
			names = append(names, c.name)
		}
	}
	names = append(names, nil)
	item := []member{
		{"type", "object"},
		{"properties", []member{
			{"transaction_id", []member{{"type", "string"}, {"enum", ids}}},
			{"category_name", []member{{"type", []string{"string", "null"}}, {"enum", names}}},
		}},
		{"required", []string{"transaction_id", "category_name"}},
		{"additionalProperties", false},
	}
	return []member{
		{"type", "object"},
		{"properties", []member{{"categorizations", []member{{"type", "array"}, {"items", item}}}}},
		{"required", []string{"categorizations"}},
		{"additionalProperties", false},
	}
}

type decision struct {
	transactionID string
	categoryID    string
}

// decisionsFrom is AutoCategorizer#decisions_from: { transaction id =>
// category id }, in the order the keys first came.
func decisionsFrom(answer orderedObject, categories []category) []decision {
	value, _ := answer.get("categorizations")
	var items []any
	switch v := value.(type) {
	case nil:
	case []any:
		items = v
	case orderedObject:
		// Array(hash) is its pairs: no Hash among them.
	default:
		items = []any{v}
	}
	var decisions []decision
	for _, raw := range items {
		item, ok := raw.(orderedObject)
		if !ok {
			continue
		}
		name, _ := item.get("category_name")
		c := categoryNamed(categories, name)
		if c == nil {
			continue
		}
		id, _ := item.get("transaction_id")
		key := rubyToS(id)
		replaced := false
		for i := range decisions {
			if decisions[i].transactionID == key {
				decisions[i].categoryID = c.id
				replaced = true
			}
		}
		if !replaced {
			decisions = append(decisions, decision{key, c.id})
		}
	}
	return decisions
}

var notWordCharacter = regexp.MustCompile(`[^\p{L}\p{N}]`)

// categoryNamed is AutoCategorizer#category_named: by exact name, else
// ignoring case and punctuation.
func categoryNamed(categories []category, name any) *category {
	if !rubyPresent(name) {
		return nil
	}
	if text, ok := name.(string); ok {
		for i := range categories {
			if categories[i].name == text {
				return &categories[i]
			}
		}
	}
	wanted := normalizedName(rubyToS(name))
	for i := range categories {
		if normalizedName(categories[i].name) == wanted {
			return &categories[i]
		}
	}
	return nil
}

func normalizedName(name string) string {
	return notWordCharacter.ReplaceAllString(strings.ReplaceAll(rubyDowncase(name), "&", "and"), "")
}

// applyDecisions is AutoCategorizer#apply, in its transaction: the
// categories still there and the transactions still uncategorized are
// locked, categorized and their category locked.
func applyDecisions(ctx context.Context, tx DB, w *writer, ids []string, decisions []decision) ([]string, error) {
	values := make([]string, 0, len(decisions))
	keys := make([]string, 0, len(decisions))
	byTransaction := map[string]string{}
	for _, d := range decisions {
		values = append(values, d.categoryID)
		keys = append(keys, d.transactionID)
		byTransaction[d.transactionID] = d.categoryID
	}
	categoryIDs, err := queryIDs(ctx, tx, `SELECT "categories"."id"::text FROM "categories" WHERE "categories"."family_id" = $1
		AND "categories"."id" = ANY($2::uuid[]) FOR UPDATE`, w.familyID, values)
	if err != nil {
		return nil, fmt.Errorf("lock categories: %w", err)
	}
	transactions, err := categorizableForAI(ctx, tx, w.familyID, ids, keys, true)
	if err != nil {
		return nil, err
	}
	var categorized []string
	for _, t := range transactions {
		categoryID, ok := byTransaction[t.id]
		if !ok || !contains(categoryIDs, categoryID) {
			continue
		}
		if _, err := w.enrich(ctx, tx, t, "category_id", categoryID, aiSource, nil); err != nil {
			return nil, err
		}
		if err := w.lockAttr(ctx, tx, t, "category_id"); err != nil {
			return nil, err
		}
		categorized = append(categorized, t.id)
	}
	return categorized, nil
}

// LogFailure is AutoCategorizeJob#log_failure.
func LogFailure(ctx context.Context, db DB, env Env, familyID string, failure *ProviderError, outstanding int) {
	w := &writer{familyID: familyID, now: env.now}
	w.debugLog(ctx, db, "error", "AI categorization failed: "+failure.Message, "AutoCategorizeJob",
		[]member{{"error_class", failure.Class}, {"outstanding", outstanding}})
}
