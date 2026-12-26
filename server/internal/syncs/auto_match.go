package syncs

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/railsjobs"
)

//go:embed auto_match.sql
var autoMatchCandidatesSQL string

const (
	// Family::AutoTransferMatchable constants.
	defaultExchangeRateTolerance = 0.1
	maxExchangeRateTolerance     = 0.5
	autoMatchDateWindow          = 4
	autoMatchRetryWait           = time.Minute
	autoMatchRetryGuardTTL       = 50 * time.Second
	autoMatchWindowMaxSteps      = 5
)

// ExchangeRateToleranceFromEnv is Family::AutoTransferMatchable.exchange_rate_tolerance
// for the value of TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE: Float() of it,
// capped at 0.5, else 0.1.
func ExchangeRateToleranceFromEnv(value string) float64 {
	tolerance, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsInf(tolerance, 0) || math.IsNaN(tolerance) || tolerance < 0 {
		return defaultExchangeRateTolerance
	}
	return min(tolerance, maxExchangeRateTolerance)
}

type matchCandidate struct {
	inflowID  string
	outflowID string
	rank      int32
}

func (c matchCandidate) legs() [2]string { return [2]string{c.inflowID, c.outflowID} }

type candidateFilter struct {
	accountID      *string
	transactionIDs []string
	onOrAfter      pgtype.Date
}

// autoMatchTransfers is Family#auto_match_transfers!: in the open (or a
// new) transaction, under the family's auto-match lock, pending transfers
// for the best candidate pairs, greedily, never reusing a transaction.
func (l *lifecycle) autoMatchTransfers(ctx context.Context, familyID string, accountID *string, onOrAfter pgtype.Date) error {
	family, err := l.family(ctx, familyID)
	if err != nil {
		return err
	}
	if family.autoMatchTransfersDisabled {
		return nil
	}
	return l.s.transaction(ctx, func() error {
		locked, err := l.lockAutoMatch(ctx, familyID)
		if err != nil {
			return err
		}
		if !locked {
			return l.queueAutoMatchRetry(ctx, familyID)
		}
		m := matcher{l: l, family: family, accountID: accountID}
		return m.run(ctx, onOrAfter)
	})
}

func (l *lifecycle) lockAutoMatch(ctx context.Context, familyID string) (bool, error) {
	var locked bool
	if err := l.s.db().QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1) AS locked`, autoMatchLockKey(familyID)).Scan(&locked); err != nil {
		return false, fmt.Errorf("auto match lock: %w", err)
	}
	return locked, nil
}

// queueAutoMatchRetry is queue_auto_match_transfers_retry: one
// AutoMatchTransfersJob a minute later, guarded in Sidekiq's Redis.
func (l *lifecycle) queueAutoMatchRetry(ctx context.Context, familyID string) error {
	queued, err := l.config.RailsJobs.SetIfAbsent(ctx, "auto_match_transfers:retry:"+familyID, "1", autoMatchRetryGuardTTL)
	if err != nil {
		return fmt.Errorf("auto match retry guard: %w", err)
	}
	if !queued {
		return nil
	}
	return l.enqueueRailsJob(ctx, "AutoMatchTransfersJob", l.s.clock().Add(autoMatchRetryWait), railsjobs.Record("Family", familyID))
}

type matcher struct {
	l         *lifecycle
	family    familyRow
	accountID *string
}

func (m matcher) run(ctx context.Context, onOrAfter pgtype.Date) error {
	candidates, err := m.candidates(ctx, candidateFilter{accountID: m.accountID, onOrAfter: onOrAfter})
	if err != nil {
		return err
	}
	var windowPairs map[[2]string]bool
	if onOrAfter.Valid {
		windowPairs = map[[2]string]bool{}
		for _, candidate := range candidates {
			windowPairs[candidate.legs()] = true
		}
		around, complete, err := m.candidatesAround(ctx, candidates)
		if err != nil {
			return err
		}
		candidates = around
		if !complete {
			windowPairs = nil
			if candidates, err = m.candidates(ctx, candidateFilter{accountID: m.accountID}); err != nil {
				return err
			}
		}
	}
	used := map[string]bool{}
	for _, candidate := range candidates {
		if used[candidate.inflowID] || used[candidate.outflowID] {
			continue
		}
		if windowPairs != nil && !windowPairs[candidate.legs()] {
			used[candidate.inflowID], used[candidate.outflowID] = true, true
			continue
		}
		created, err := m.findOrCreateTransfer(ctx, candidate)
		if err != nil {
			return err
		}
		if created {
			used[candidate.inflowID], used[candidate.outflowID] = true, true
		}
	}
	return nil
}

// candidatesAround is transfer_match_candidates_around; complete is false
// when the chain was too long to follow.
func (m matcher) candidatesAround(ctx context.Context, candidates []matchCandidate) ([]matchCandidate, bool, error) {
	legs := map[string]bool{}
	for _, candidate := range candidates {
		legs[candidate.inflowID], legs[candidate.outflowID] = true, true
	}
	if len(legs) == 0 {
		return candidates, true, nil
	}
	for range autoMatchWindowMaxSteps {
		ids := make([]string, 0, len(legs))
		for id := range legs {
			ids = append(ids, id)
		}
		var err error
		candidates, err = m.candidates(ctx, candidateFilter{accountID: m.accountID, transactionIDs: ids})
		if err != nil {
			return nil, false, err
		}
		reached := map[string]bool{}
		for id := range legs {
			reached[id] = true
		}
		for _, candidate := range candidates {
			reached[candidate.inflowID], reached[candidate.outflowID] = true, true
		}
		if len(reached) == len(legs) {
			return candidates, true, nil
		}
		legs = reached
	}
	return nil, false, nil
}

// candidates is transfer_match_candidates with auto_match_transfers!'s
// options.
func (m matcher) candidates(ctx context.Context, filter candidateFilter) ([]matchCandidate, error) {
	tolerance := m.l.config.ExchangeRateTolerance
	args := pgx.NamedArgs{
		"date_window":                     autoMatchDateWindow,
		"family_id":                       m.family.id,
		"family_currency":                 balance.PrimaryCurrencyCode(m.family.currency),
		"account_id":                      filter.accountID,
		"filter_transaction_ids":          filter.transactionIDs != nil,
		"transaction_ids":                 orEmpty(filter.transactionIDs),
		"window_start":                    nil,
		"window_end":                      nil,
		"on_or_after":                     nil,
		"displace_pending_cross_currency": true,
		"lower_exchange_rate_bound":       strconv.FormatFloat(1-tolerance, 'g', -1, 64),
		"upper_exchange_rate_bound":       strconv.FormatFloat(1+tolerance, 'g', -1, 64),
	}
	var windowStart, windowEnd *time.Time
	if len(filter.transactionIDs) > 0 {
		first, last, err := m.transactionDateSpan(ctx, filter.transactionIDs)
		if err != nil {
			return nil, err
		}
		if first != nil {
			start, end := first.AddDate(0, 0, -autoMatchDateWindow), last.AddDate(0, 0, autoMatchDateWindow)
			windowStart, windowEnd = &start, &end
		}
	}
	if filter.onOrAfter.Valid {
		earliest := filter.onOrAfter.Time.AddDate(0, 0, -autoMatchDateWindow)
		if windowStart == nil || earliest.After(*windowStart) {
			windowStart = &earliest
		}
		args["on_or_after"] = filter.onOrAfter
	}
	if windowStart != nil {
		args["window_start"] = pgtype.Date{Time: *windowStart, Valid: true}
	}
	if windowEnd != nil {
		args["window_end"] = pgtype.Date{Time: *windowEnd, Valid: true}
	}
	rows, err := m.l.s.db().Query(ctx, autoMatchCandidatesSQL, args)
	if err != nil {
		return nil, fmt.Errorf("transfer match candidates: %w", err)
	}
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (matchCandidate, error) {
		var c matchCandidate
		err := row.Scan(&c.inflowID, &c.outflowID, &c.rank)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("read transfer match candidates: %w", err)
	}
	return candidates, nil
}

// transactionDateSpan is transfer_match_window's MIN and MAX entry dates.
func (m matcher) transactionDateSpan(ctx context.Context, ids []string) (*time.Time, *time.Time, error) {
	var first, last pgtype.Date
	err := m.l.s.db().QueryRow(ctx, `SELECT MIN(entries.date), MAX(entries.date) FROM entries
		WHERE entries.entryable_type = 'Transaction' AND entries.entryable_id = ANY ($1::uuid[]) LIMIT 1`, ids).Scan(&first, &last)
	if err != nil {
		return nil, nil, fmt.Errorf("transfer match window: %w", err)
	}
	if !first.Valid {
		return nil, nil, nil
	}
	return &first.Time, &last.Time, nil
}

func orEmpty(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// errSkipPair rolls the pair's savepoint back without failing the run.
var errSkipPair = errors.New("skip pair")

// findOrCreateTransfer is find_or_create_transfer!: in a savepoint, the
// displacement of pending cross-currency guesses for an exact pair, then
// Transfer.find_or_create_by!. It reports whether the pair now has its
// transfer; a lock held elsewhere or a concurrent insert of another pair
// skips it.
func (m matcher) findOrCreateTransfer(ctx context.Context, candidate matchCandidate) (bool, error) {
	found := false
	err := m.l.s.savepoint(ctx, func() error {
		if candidate.rank == 0 {
			displaced, err := m.displacePendingGuesses(ctx, candidate)
			if err != nil {
				return err
			}
			if !displaced {
				return errSkipPair
			}
		}
		var err error
		found, err = m.findOrCreate(ctx, candidate)
		return err
	})
	switch {
	case err == nil:
		return found, nil
	case errors.Is(err, errSkipPair):
		return false, nil
	case pgErrorCode(err) == "55P03":
		return false, nil
	case pgErrorCode(err) == "23505", errors.Is(err, errTaken):
		return m.existingTransfer(ctx, candidate)
	}
	return false, err
}

var errTaken = errors.New("a transaction of the pair is taken by another transfer")

func (m matcher) findOrCreate(ctx context.Context, candidate matchCandidate) (bool, error) {
	db := m.l.s.db()
	var id string
	err := db.QueryRow(ctx, `SELECT id FROM transfers WHERE inflow_transaction_id = $1 AND outflow_transaction_id = $2 LIMIT 1`,
		candidate.inflowID, candidate.outflowID).Scan(&id)
	if err == nil {
		return true, nil
	}
	if !isNoRows(err) {
		return false, fmt.Errorf("find transfer: %w", err)
	}
	if err := m.validateTransfer(ctx, candidate); err != nil {
		return false, err
	}
	now := ts(m.l.s.now())
	_, err = db.Exec(ctx, `INSERT INTO transfers (inflow_transaction_id, outflow_transaction_id, status, notes, amount, created_at, updated_at)
		VALUES ($1, $2, 'pending', NULL, 0.0, $3, $3)`, candidate.inflowID, candidate.outflowID, now)
	if err != nil {
		return false, fmt.Errorf("create transfer: %w", err)
	}
	return true, nil
}

type transferLeg struct {
	accountID string
	familyID  string
	amount    decimal.Decimal
	currency  *string
	date      time.Time
}

// validateTransfer runs Transfer's validations as create! does: a taken
// transaction (uniqueness) skips the pair, any other failure raises
// ActiveRecord::RecordInvalid and ends the run.
func (m matcher) validateTransfer(ctx context.Context, candidate matchCandidate) error {
	db := m.l.s.db()
	var takenIn, takenOut bool
	err := db.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM transfers WHERE inflow_transaction_id = $1),
		EXISTS (SELECT 1 FROM transfers WHERE outflow_transaction_id = $2)`, candidate.inflowID, candidate.outflowID).Scan(&takenIn, &takenOut)
	if err != nil {
		return fmt.Errorf("transfer uniqueness: %w", err)
	}
	if takenIn || takenOut {
		return errTaken
	}
	inflow, err := m.leg(ctx, candidate.inflowID)
	if err != nil {
		return err
	}
	outflow, err := m.leg(ctx, candidate.outflowID)
	if err != nil {
		return err
	}
	var failures []string
	if inflow.accountID == outflow.accountID {
		failures = append(failures, "Transfer must have different accounts")
	}
	opposite := inflow.amount.IsNegative() && outflow.amount.IsPositive()
	if sameCurrency(inflow.currency, outflow.currency) && !inflow.amount.Add(outflow.amount).IsZero() {
		opposite = false
	}
	if !opposite {
		failures = append(failures, "Transfer transactions must have opposite amounts")
	}
	if days := math.Abs(inflow.date.Sub(outflow.date).Hours() / 24); days > autoMatchDateWindow {
		failures = append(failures, "Transfer transaction dates must be within 4 days")
	}
	if inflow.familyID != outflow.familyID {
		failures = append(failures, "Transfer must have the same family")
	}
	if len(failures) > 0 {
		return &recordInvalid{"Validation failed: " + strings.Join(failures, ", ")}
	}
	return nil
}

type recordInvalid struct{ message string }

func (e *recordInvalid) Error() string       { return e.message }
func (e *recordInvalid) RubyMessage() string { return e.message }
func (e *recordInvalid) RubyClass() string   { return "ActiveRecord::RecordInvalid" }

func (m matcher) leg(ctx context.Context, transactionID string) (transferLeg, error) {
	var leg transferLeg
	var amount pgtype.Numeric
	var date pgtype.Date
	err := m.l.s.db().QueryRow(ctx, `SELECT e.account_id, a.family_id, e.amount, e.currency, e.date
		FROM entries e JOIN accounts a ON a.id = e.account_id
		WHERE e.entryable_type = 'Transaction' AND e.entryable_id = $1 LIMIT 1`, transactionID).
		Scan(&leg.accountID, &leg.familyID, &amount, &leg.currency, &date)
	if err != nil {
		return leg, fmt.Errorf("transfer leg %s: %w", transactionID, err)
	}
	if leg.amount, err = numericDecimal(amount); err != nil {
		return leg, fmt.Errorf("transfer leg %s amount: %w", transactionID, err)
	}
	leg.date = date.Time
	return leg, nil
}

func (m matcher) existingTransfer(ctx context.Context, candidate matchCandidate) (bool, error) {
	var id string
	err := m.l.s.db().QueryRow(ctx, `SELECT id FROM transfers WHERE inflow_transaction_id = $1 AND outflow_transaction_id = $2 LIMIT 1`,
		candidate.inflowID, candidate.outflowID).Scan(&id)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("existing transfer: %w", err)
	}
	return true, nil
}

// displacePendingGuesses is displace_pending_cross_currency_guesses!.
func (m matcher) displacePendingGuesses(ctx context.Context, candidate matchCandidate) (bool, error) {
	db := m.l.s.db()
	legs := []string{candidate.inflowID, candidate.outflowID}
	locked, err := m.l.ids(ctx, `SELECT id FROM transfers WHERE inflow_transaction_id = ANY ($1::uuid[]) OR outflow_transaction_id = ANY ($1::uuid[])
		ORDER BY id FOR UPDATE NOWAIT`, legs)
	if err != nil {
		return false, err
	}
	if len(locked) == 0 {
		return true, nil
	}
	guessLegs, err := m.l.ids(ctx, `SELECT leg FROM transfers, LATERAL (VALUES (inflow_transaction_id), (outflow_transaction_id)) legs(leg)
		WHERE transfers.id = ANY ($1::uuid[])`, locked)
	if err != nil {
		return false, fmt.Errorf("guess legs: %w", err)
	}
	exact, err := m.exactPairUnderLock(ctx, candidate, guessLegs)
	if err != nil || !exact {
		return false, err
	}
	displaceable, err := m.l.ids(ctx, `SELECT transfers.id FROM transfers WHERE transfers.id = ANY ($1::uuid[]) AND `+displaceableTransferSQL+` ORDER BY transfers.id`, locked)
	if err != nil {
		return false, fmt.Errorf("displaceable transfers: %w", err)
	}
	for _, id := range displaceable {
		if err := m.destroyPendingTransfer(ctx, id); err != nil {
			return false, err
		}
	}
	var blocked bool
	err = db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM transfers WHERE id = ANY ($1::uuid[])
		AND NOT (inflow_transaction_id = $2 AND outflow_transaction_id = $3))`, locked, candidate.inflowID, candidate.outflowID).Scan(&blocked)
	if err != nil {
		return false, fmt.Errorf("blocking transfers: %w", err)
	}
	return !blocked, nil
}

// destroyPendingTransfer is destroy! of a displaceable guess: pending, with
// no fees, so its callbacks change nothing but read its row under lock.
func (m matcher) destroyPendingTransfer(ctx context.Context, id string) error {
	db := m.l.s.db()
	var status string
	if err := db.QueryRow(ctx, `SELECT status FROM transfers WHERE id = $1 LIMIT 1 FOR UPDATE`, id).Scan(&status); err != nil {
		return fmt.Errorf("lock transfer %s: %w", id, err)
	}
	if status != "pending" {
		return fmt.Errorf("transfer %s became %s while being displaced", id, status)
	}
	if _, err := db.Exec(ctx, `DELETE FROM transfers WHERE id = $1`, id); err != nil {
		return fmt.Errorf("destroy transfer %s: %w", id, err)
	}
	return nil
}

// exactPairUnderLock is exact_pair_under_lock?.
func (m matcher) exactPairUnderLock(ctx context.Context, candidate matchCandidate, alsoLock []string) (bool, error) {
	db := m.l.s.db()
	lockIDs := uniqueIDs(append([]string{candidate.inflowID, candidate.outflowID}, alsoLock...))
	categories := map[string]*string{}
	rows, err := db.Query(ctx, `SELECT id::text, category_id::text FROM transactions WHERE id = ANY ($1::uuid[]) ORDER BY id FOR UPDATE NOWAIT`, lockIDs)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var id string
		var category *string
		if err := rows.Scan(&id, &category); err != nil {
			rows.Close()
			return false, err
		}
		categories[id] = category
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	type lockedEntry struct {
		excluded bool
		currency *string
		amount   decimal.Decimal
	}
	entries := map[string]lockedEntry{}
	rows, err = db.Query(ctx, `SELECT entryable_id::text, excluded, currency, amount FROM entries
		WHERE entryable_type = 'Transaction' AND entryable_id = ANY ($1::uuid[]) ORDER BY id FOR UPDATE NOWAIT`, lockIDs)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var id string
		var entry lockedEntry
		var amount pgtype.Numeric
		if err := rows.Scan(&id, &entry.excluded, &entry.currency, &amount); err != nil {
			rows.Close()
			return false, err
		}
		if entry.amount, err = numericDecimal(amount); err != nil {
			rows.Close()
			return false, err
		}
		entries[id] = entry
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	inflow, inOK := entries[candidate.inflowID]
	outflow, outOK := entries[candidate.outflowID]
	if !inOK || !outOK || inflow.excluded || outflow.excluded {
		return false, nil
	}
	inCategory, outCategory := categories[candidate.inflowID], categories[candidate.outflowID]
	if inCategory != nil && outCategory != nil && *inCategory != *outCategory {
		return false, nil
	}
	return sameCurrency(inflow.currency, outflow.currency) && inflow.amount.IsNegative() && inflow.amount.Equal(outflow.amount.Neg()), nil
}

const displaceableTransferSQL = `(
  transfers.status = 'pending' AND
  EXISTS (
    SELECT 1
    FROM transactions displaced_inflows
    JOIN entries displaced_inflow_entries ON (
      displaced_inflow_entries.entryable_type = 'Transaction' AND
      displaced_inflow_entries.entryable_id = displaced_inflows.id
    )
    JOIN transactions displaced_outflows ON displaced_outflows.id = transfers.outflow_transaction_id
    JOIN entries displaced_outflow_entries ON (
      displaced_outflow_entries.entryable_type = 'Transaction' AND
      displaced_outflow_entries.entryable_id = displaced_outflows.id
    )
    WHERE
      displaced_inflows.id = transfers.inflow_transaction_id AND
      displaced_inflows.kind = 'standard' AND
      displaced_outflows.kind = 'standard' AND
      displaced_inflow_entries.currency <> displaced_outflow_entries.currency
  ) AND
  NOT EXISTS (
    SELECT 1 FROM transactions displaced_fees
    WHERE displaced_fees.transfer_id = transfers.id
  ) AND
  (transfers.notes IS NULL OR btrim(transfers.notes) = '')
)`

func sameCurrency(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func uniqueIDs(ids []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func numericDecimal(n pgtype.Numeric) (decimal.Decimal, error) {
	if !n.Valid {
		return decimal.Zero, nil
	}
	if n.NaN || n.InfinityModifier != pgtype.Finite {
		return decimal.Zero, fmt.Errorf("numeric is not finite")
	}
	return decimal.NewFromBigInt(n.Int, n.Exp), nil
}

func pgErrorCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}
