package categorize

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	similarSource = "similar"
	bayesSource   = "bayes"
	aiSource      = "ai"
)

// Job is one run of a job: its family and the zone it runs in
// (Time.use_zone of the job's timezone).
type Job struct {
	FamilyID string
	Location *time.Location
}

// CategorizeResult is what CategorizeNewTransactions leaves to the caller:
// AutoCategorizeJob.perform_later(family, AutoCategorize) when Queue is set.
type CategorizeResult struct {
	Queue          bool
	AutoCategorize []string
}

// CategorizeNewTransactions is Family#categorize_new_transactions
// (CategorizeTransactionsJob). A HandOff error comes before any write.
func CategorizeNewTransactions(ctx context.Context, db DB, env Env, job Job) (CategorizeResult, error) {
	fam, err := loadFamily(ctx, db, job.FamilyID)
	if err != nil {
		return CategorizeResult{}, err
	}
	if fam.settings.AmountField {
		// Math.log10 is libm's; Go's differs in the last bits.
		return CategorizeResult{}, HandOff{Reason: "bayes amount_field is on"}
	}
	if err := checkExcludedCategoryIDs(fam.settings); err != nil {
		return CategorizeResult{}, err
	}
	provider, err := loadProviderConfig(ctx, db, env)
	if err != nil {
		return CategorizeResult{}, err
	}
	w := &writer{familyID: fam.id, location: job.Location, now: env.now}
	if err := fillSimilarMerchants(ctx, db, w, fam); err != nil {
		return CategorizeResult{}, err
	}
	if err := bayesCategorizeUncategorized(ctx, db, w, fam); err != nil {
		return CategorizeResult{}, err
	}
	if !provider.configured() {
		return CategorizeResult{}, nil
	}
	consented, err := aiConsented(ctx, db, fam.id)
	if err != nil || !consented {
		return CategorizeResult{}, err
	}
	ids, err := uncategorizedEnrichableIDs(ctx, db, fam.id)
	if err != nil {
		return CategorizeResult{}, err
	}
	return CategorizeResult{Queue: len(ids) > 0, AutoCategorize: ids}, nil
}

func checkExcludedCategoryIDs(settings BayesSettings) error {
	for _, id := range settings.ExcludedCategoryIDs {
		if _, ok := castUUID(id); !ok {
			return HandOff{Reason: "bayes excluded_category_ids holds a value that is not a UUID"}
		}
	}
	return nil
}

// Family#ai_consented?
func aiConsented(ctx context.Context, db DB, familyID string) (bool, error) {
	var exists bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE users.family_id = $1
		AND users.role IN ('admin', 'super_admin') AND users.active = TRUE AND users.ai_enabled = TRUE)`, familyID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("ai consent: %w", err)
	}
	return exists, nil
}

// The ids Family#auto_categorize_entries_later(entries) queues.
func uncategorizedEnrichableIDs(ctx context.Context, db DB, familyID string) ([]string, error) {
	ids, err := queryIDs(ctx, db, `SELECT "transactions"."id"::text `+familyTransactionsFrom+`
		AND "transactions"."id" IN (SELECT "entries"."entryable_id" FROM "entries"
		  INNER JOIN "accounts" ON "entries"."account_id" = "accounts"."id"
		  INNER JOIN "accounts" "accounts_entries" ON "accounts_entries"."id" = "entries"."account_id"
		  INNER JOIN transactions ON transactions.id = entries.entryable_id AND entries.entryable_type = 'Transaction'
		  WHERE "accounts"."family_id" = $1 AND "accounts"."status" IN ('draft', 'active') AND "transactions"."category_id" IS NULL
		  AND `+kindNotIn(uncategorizedKinds)+` AND "entries"."excluded" = FALSE
		  AND (NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = entries.id)))
		AND `+notLocked("category_id"), familyID)
	if err != nil {
		return nil, fmt.Errorf("uncategorized transactions: %w", err)
	}
	return ids, nil
}

// fillSimilarMerchants is Family::Categorizable#fill_similar_merchants with
// Family::SimilarMerchantFiller#fill.
func fillSimilarMerchants(ctx context.Context, db DB, w *writer, fam *family) error {
	ids, err := queryIDs(ctx, db, `SELECT "transactions"."id"::text `+categorizableFrom+`
		AND "transactions"."merchant_id" IS NULL AND `+kindNotIn(transferKinds)+` AND `+notLocked("merchant_id"), fam.id)
	if err != nil {
		return fmt.Errorf("transactions without merchant: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	filled, err := fillMerchants(ctx, db, w, fam, ids)
	if err != nil {
		return err
	}
	return w.debugLog(ctx, db, "info", fmt.Sprintf("Near-duplicate merchant fill gave %d of %d transactions a merchant", filled, len(ids)),
		"Family", []member{{"requested_count", len(ids)}, {"filled_count", filled}})
}

func fillMerchants(ctx context.Context, db DB, w *writer, fam *family, ids []string) (int, error) {
	settings := fam.settings
	pool, err := similarPool(ctx, db, w, fam)
	if err != nil {
		return 0, err
	}
	if int64(len(pool)) < settings.SimilarMinNeighbours {
		return 0, nil
	}
	matcher := newSimilarMatcher(pool, settings.SimilarThreshold, settings.SimilarMinNeighbours, settings.SimilarCommonShare)
	targetIDs, err := queryIDs(ctx, db, `SELECT "transactions"."id"::text `+familyTransactionsFrom+`
		AND "transactions"."id" = ANY($2::uuid[]) AND "transactions"."merchant_id" IS NULL AND `+notLocked("merchant_id")+`
		AND `+kindNotIn(transferKinds)+` ORDER BY "transactions"."id"`, fam.id, ids)
	if err != nil {
		return 0, fmt.Errorf("transactions to fill: %w", err)
	}
	targets, err := loadTransactions(ctx, db, targetIDs)
	if err != nil {
		return 0, err
	}
	filled := 0
	for _, t := range targets {
		merchantID, ok := matcher.agreed(t)
		if !ok {
			continue
		}
		var metadata []member
		if settings.LockSimilarMerchants {
			metadata = []member{{"locked_by_similar", true}}
		}
		done, err := w.inTransaction(ctx, db, func(tx DB) (bool, error) {
			modified, err := w.enrich(ctx, tx, t, "merchant_id", merchantID, similarSource, metadata)
			if err != nil || !modified || !settings.LockSimilarMerchants {
				return modified, err
			}
			return true, w.lockAttr(ctx, tx, t, "merchant_id")
		})
		if err != nil {
			return 0, err
		}
		if done {
			filled++
		}
	}
	return filled, nil
}

// similarPool is SimilarMerchantFiller#pool.
func similarPool(ctx context.Context, db DB, w *writer, fam *family) ([]*transaction, error) {
	settings := fam.settings
	sql := `SELECT "transactions"."id"::text ` + categorizableFrom + `
		AND "transactions"."merchant_id" IS NOT NULL AND ` + kindNotIn(transferKinds)
	args := []any{fam.id}
	if settings.SimilarSkipSelf {
		cutoff := graceCutoff(w.now(), w.location, settings.SimilarSelfGraceDays)
		sql += ` AND NOT (` + enrichedFrom("merchant_id", similarSource, "$2", "") +
			` AND (NOT (transactions.locked_attributes ? 'merchant_id') OR ` + enrichedFrom("merchant_id", similarSource, "", `{"locked_by_similar":true}`) + `))`
		args = append(args, pgtype.Timestamp{Time: cutoff, Valid: true})
	}
	sql += ` ORDER BY transactions.created_at DESC, transactions.id DESC LIMIT ` + strconv.FormatInt(settings.MaxTrainingTransactions, 10)
	ids, err := queryIDs(ctx, db, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("similar merchant pool: %w", err)
	}
	return loadTransactions(ctx, db, ids)
}

// enrichedFrom is Transaction.enriched_from_sql for one source; since is
// a placeholder, metadata JSON text.
func enrichedFrom(attribute, source, since, metadata string) string {
	sql := `EXISTS ( SELECT 1 FROM data_enrichments de WHERE de.enrichable_type = 'Transaction' AND de.enrichable_id = transactions.id
		AND de.attribute_name = '` + attribute + `' AND de.source IN ('` + source + `') AND de.value = to_jsonb(transactions.` + attribute + `::text)
		AND de.metadata->>'superseded' IS DISTINCT FROM 'true'`
	if since != "" {
		sql += ` AND de.updated_at > ` + since
	}
	if metadata != "" {
		sql += ` AND de.metadata @> CAST('` + metadata + `' AS jsonb)`
	}
	return sql + `)`
}

// bayesCategorizeUncategorized is Family::Categorizable#bayes_categorize_uncategorized
// with BayesCategorizer#classify_and_apply.
func bayesCategorizeUncategorized(ctx context.Context, db DB, w *writer, fam *family) error {
	scope := categorizableFrom + ` AND "entries"."excluded" = FALSE AND "transactions"."category_id" IS NULL
		AND ` + kindNotIn(uncategorizedKinds) + ` AND ` + notLocked("category_id")
	var requested int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) `+scope, fam.id).Scan(&requested); err != nil {
		return fmt.Errorf("count uncategorized: %w", err)
	}
	if requested == 0 {
		return nil
	}
	categorized, modified, err := classifyAndApply(ctx, db, w, fam, scope)
	if err != nil {
		return err
	}
	return w.debugLog(ctx, db, "info", fmt.Sprintf("Bayesian categorization categorized %d of %d transactions", categorized, requested),
		"Family", []member{{"requested_count", requested}, {"categorized_count", categorized}, {"modified_count", modified}})
}

func classifyAndApply(ctx context.Context, db DB, w *writer, fam *family, scope string) (int, int, error) {
	settings := fam.settings
	training, err := trainingTransactions(ctx, db, w, fam)
	if err != nil {
		return 0, 0, err
	}
	model := newBayes(settings, training)
	if !model.enoughTrainingData() {
		return 0, 0, nil
	}
	ids, err := queryIDs(ctx, db, `SELECT "transactions"."id"::text `+familyTransactionsFrom+`
		AND "transactions"."id" IN (SELECT "transactions"."id" `+scope+`) AND "transactions"."category_id" IS NULL
		AND `+notLocked("category_id")+` ORDER BY "transactions"."id"`, fam.id)
	if err != nil {
		return 0, 0, fmt.Errorf("transactions to classify: %w", err)
	}
	targets, err := loadTransactions(ctx, db, ids)
	if err != nil {
		return 0, 0, err
	}
	categorized, modified := 0, 0
	for _, t := range targets {
		categoryID, confidence, ok := model.classify(t)
		if !ok {
			continue
		}
		metadata := []member{{"confidence", rubyRound(confidence, 3)}, {"model", bayesModelVersion}, {"settings", settings.Digest()}}
		if settings.LockResults {
			metadata = append(metadata, member{"locked_by_bayes", true})
		}
		applied, err := w.inTransaction(ctx, db, func(tx DB) (bool, error) {
			current, err := lockTransaction(ctx, tx, t)
			if err != nil {
				return false, err
			}
			if current.categoryID != nil || contains(uncategorizedKinds, current.kind) {
				return false, nil
			}
			wasModified, err := w.enrich(ctx, tx, current, "category_id", categoryID, bayesSource, metadata)
			if err != nil {
				return false, err
			}
			if settings.LockResults {
				if err := w.lockAttr(ctx, tx, current, "category_id"); err != nil {
					return false, err
				}
			}
			if wasModified {
				modified++
			}
			return true, nil
		})
		if err != nil {
			return 0, 0, err
		}
		if applied {
			categorized++
		}
	}
	return categorized, modified, nil
}

// lockTransaction is with_lock: the row reloaded FOR UPDATE.
func lockTransaction(ctx context.Context, db DB, t *transaction) (*transaction, error) {
	var categoryID, merchantID, locked *string
	var kind string
	err := db.QueryRow(ctx, `SELECT category_id::text, merchant_id::text, kind, locked_attributes::text
		FROM transactions WHERE id = $1 LIMIT 1 FOR UPDATE`, t.id).Scan(&categoryID, &merchantID, &kind, &locked)
	if err != nil {
		return nil, fmt.Errorf("lock transaction %s: %w", t.id, err)
	}
	reloaded := *t
	reloaded.categoryID, reloaded.merchantID, reloaded.kind = categoryID, merchantID, kind
	if reloaded.locked, err = parseLocked(locked); err != nil {
		return nil, fmt.Errorf("transaction %s locked_attributes: %w", t.id, err)
	}
	return &reloaded, nil
}

// trainingTransactions is BayesCategorizer#training_transactions.
func trainingTransactions(ctx context.Context, db DB, w *writer, fam *family) ([]*transaction, error) {
	settings := fam.settings
	sql := `SELECT "transactions"."id"::text ` + familyTransactionsFrom + ` AND "transactions"."category_id" IS NOT NULL`
	args := []any{fam.id}
	excluded, err := excludedCategories(ctx, db, fam)
	if err != nil {
		return nil, err
	}
	if len(excluded) > 0 {
		args = append(args, excluded)
		sql += fmt.Sprintf(` AND NOT ("transactions"."category_id" = ANY($%d::uuid[]))`, len(args))
	}
	if settings.ExcludeTransfers {
		sql += ` AND ` + kindNotIn(transferKinds)
	}
	if settings.SkipSelfLabels {
		args = append(args, pgtype.Timestamp{Time: graceCutoff(w.now(), w.location, settings.SelfLabelGraceDays), Valid: true})
		sql += ` AND NOT (` + enrichedFrom("category_id", bayesSource, fmt.Sprintf("$%d", len(args)), "") +
			` AND (NOT (transactions.locked_attributes ? 'category_id') OR ` + enrichedFrom("category_id", bayesSource, "", `{"locked_by_bayes":true}`) + `))`
	}
	sql += ` ORDER BY transactions.created_at DESC, transactions.id DESC LIMIT ` + strconv.FormatInt(settings.MaxTrainingTransactions, 10)
	ids, err := queryIDs(ctx, db, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("bayes training transactions: %w", err)
	}
	return loadTransactions(ctx, db, ids)
}

// excludedCategories is BayesCategorizer#excluded_category_ids, cast.
func excludedCategories(ctx context.Context, db DB, fam *family) ([]string, error) {
	var ids []string
	for _, id := range fam.settings.ExcludedCategoryIDs {
		cast, _ := castUUID(id)
		ids = append(ids, cast)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	children, err := queryIDs(ctx, db, `SELECT id::text FROM categories WHERE family_id = $1 AND parent_id = ANY($2::uuid[])`, fam.id, ids)
	if err != nil {
		return nil, fmt.Errorf("excluded subcategories: %w", err)
	}
	return append(ids, children...), nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
