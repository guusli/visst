package ebimport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/enablebanking"
)

var (
	balanceTypePriority = []string{
		"CLBD", "closingBooked", "ITBD", "interimBooked", "OPBD", "openingBooked",
		"PRCD", "previouslyClosedBooked", "XPCD", "expected", "CLAV", "closingAvailable", "ITAV", "interimAvailable",
	}
	availableCreditBalanceTypePriority = uniqStrings(append([]string{"CLAV", "closingAvailable", "ITAV", "interimAvailable"}, balanceTypePriority...))

	periodBoundaryTypes         = stringSet("clbd", "closingbooked", "opbd", "openingbooked", "prcd", "previouslyclosedbooked")
	freshnessBalanceTypes       = []string{"itbd", "interimbooked", "xpcd", "expected", "clav", "closingavailable", "itav", "interimavailable"}
	closingBookedFreshnessTypes = uniqStrings(append([]string{"itbd", "interimbooked", "opbd", "openingbooked", "prcd", "previouslyclosedbooked"}, freshnessBalanceTypes...))
	availableFreshnessTypes     = stringSet("clav", "closingavailable", "itav", "interimavailable")
	availableBalanceTypes       = stringSet("itav", "interimavailable")
	expectedBalanceTypes        = stringSet("xpcd", "expected")
	verifiedTiebreakStages      = stringSet("last_committed_transaction", "credit_limit", "anchor")
	balanceTiebreakTolerance    = decimal.RequireFromString("0.01")
	leadingDecimal              = regexp.MustCompile(`^\s*[-+]?(\d[\d_]*)?(\.\d+)?([eE][-+]?\d+)?`)
)

func stringSet(values ...string) map[string]bool {
	out := map[string]bool{}
	for _, value := range values {
		out[value] = true
	}
	return out
}

func uniqStrings(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func indexOf(values []string, value string) int {
	for index, candidate := range values {
		if candidate == value {
			return index
		}
	}
	return -1
}

func normalizeBalanceType(value any) string {
	text := rubyToS(value)
	text = strings.NewReplacer("_", "", "-", "").Replace(text)
	return strings.ToLower(text)
}

// toD is String#to_d (and Numeric#to_d): the leading number, 0 for none.
func toD(v any) decimal.Decimal {
	if n, ok := v.(Number); ok {
		if d, err := decimal.NewFromString(jsonNumberText(n)); err == nil {
			return d
		}
	}
	match := leadingDecimal.FindString(rubyToS(v))
	match = strings.ReplaceAll(strings.TrimSpace(match), "_", "")
	if d, err := decimal.NewFromString(match); err == nil {
		return d
	}
	return decimal.Zero
}

func balanceAmountValue(balance *Object) any {
	return or(dig(balance, "balance_amount", "amount"), balance.Get("amount"))
}

func balanceCurrency(balance *Object) *string {
	return parseCurrency(or(dig(balance, "balance_amount", "currency"), balance.Get("currency")))
}

// signedBalanceAmount is signed_balance_amount.
func signedBalanceAmount(balance *Object) *decimal.Decimal {
	amount := balanceAmountValue(balance)
	if blank(amount) {
		return nil
	}
	parsed, ok := bigDecimal(amount)
	if !ok {
		return nil
	}
	if strings.ToUpper(rubyToS(balance.Get("credit_debit_indicator"))) == "DBIT" {
		parsed = parsed.Neg()
	}
	return &parsed
}

func parseReferenceDate(value any) *Date {
	if blank(value) {
		return nil
	}
	date, err := rubyDateParse(rubyToS(value))
	if err != nil {
		return nil
	}
	return &date
}

func balanceFreshnessDate(balance *Object) *Date {
	if date := parseReferenceDate(balance.Get("reference_date")); date != nil {
		return date
	}
	return parseReferenceDate(balance.Get("last_change_date_time"))
}

// fetchAndUpdateBalance is fetch_and_update_balance: false when the balance
// was not refreshed.
func (i *importer) fetchAndUpdateBalance(ctx context.Context, b *bankAccount) bool {
	r := i.r
	ok, err := i.updateBalance(ctx, b)
	if err == nil {
		return ok
	}
	if ctx.Err() != nil {
		return false
	}
	i.promote(i.handleSyncError(ctx, err, false))
	r.log.Error("EnableBankingItem::Importer - Error fetching balance", "uid", deref(b.UID), "error", err)
	i.captureBalanceSyncError(ctx, b, err)
	if markErr := i.markBalanceUnavailable(ctx, b); markErr != nil {
		r.log.Error("EnableBankingItem::Importer - mark balance unavailable failed", "error", markErr)
	}
	return false
}

func (i *importer) updateBalance(ctx context.Context, b *bankAccount) (bool, error) {
	r := i.r
	text, err := r.provider.AccountBalances(ctx, b.apiAccountID(), r.psuHeaders())
	if err != nil {
		return false, err
	}
	data, err := parseResponseObject(text)
	if err != nil {
		return false, err
	}
	var balances []*Object
	switch raw := data.Get("balances").(type) {
	case []any:
		for _, item := range raw {
			if object, ok := item.(*Object); ok {
				balances = append(balances, object)
			} else {
				balances = append(balances, NewObject())
			}
		}
	case *Object:
		balances = append(balances, raw)
	}
	if len(balances) == 0 {
		return false, i.markBalanceUnavailable(ctx, b)
	}
	currency, kept, skipped := splitBalancesByCurrency(balances, b)
	balance, stage, err := i.selectCurrentBalance(ctx, kept, b, i.preferAvailable(b))
	if err != nil {
		return false, err
	}
	if balance == nil || balance.Len() == 0 {
		return false, i.markBalanceUnavailable(ctx, b)
	}
	amount := balanceAmountValue(balance)
	if !present(amount) {
		return false, i.markBalanceUnavailable(ctx, b)
	}
	parsed := toD(amount)
	if strings.ToUpper(rubyToS(balance.Get("credit_debit_indicator"))) == "DBIT" {
		parsed = parsed.Neg()
	}
	if i.pendingAdjustmentUnknown(b, balance) {
		r.log.Warn("EnableBankingItem::Importer - Keeping the previous balance: the transaction fetch failed", "uid", deref(b.UID))
		return false, i.markBalanceUnavailable(ctx, b)
	}
	var pendingTotal *decimal.Decimal
	if flows, known := i.pendingBalanceFlows(b, balance, false); known {
		total := decimal.Zero
		for _, flow := range flows {
			total = total.Add(flow.Abs())
		}
		pendingTotal = &total
	}
	pendingUnknown := i.pendingAdjusted(b, balance) && i.pendingSetIncomplete[b.ID]
	if pendingUnknown {
		pendingTotal = nil
	}
	adjustment, _ := i.pendingBalanceAdjustment(b, balance)
	current := parsed.Add(adjustment)
	nextCurrency := balanceCurrency(balance)
	if nextCurrency == nil {
		nextCurrency = b.Currency
	}
	verified := !pendingUnknown && (stage == "" || verifiedTiebreakStages[stage])

	written := false
	err = inTx(ctx, r.pool, func(tx pgx.Tx) error {
		locked, err := r.reloadBankAccount(ctx, tx, b.ID, true)
		if err != nil {
			return err
		}
		*b = *locked
		if locked.Ignored {
			return nil
		}
		c := changes{}
		currentRounded := roundScale(current, 4)
		if b.CurrentBalance == nil || !b.CurrentBalance.Equal(currentRounded) {
			c.set("current_balance", currentRounded.String())
		}
		pendingRounded := roundScalePtr(pendingTotal, 4)
		if !equalDecimals(b.PendingTotal, pendingRounded) {
			c.set("pending_total", decimalArg(pendingRounded))
		}
		if !equalPtr(b.Currency, nextCurrency) {
			c.set("currency", nextCurrency)
		}
		if b.BalanceEvidenceVerified != verified {
			c.set("balance_evidence_verified", verified)
		}
		if !c.empty() && blank(deref(nextCurrency)) {
			return &SyncError{Message: "Validation failed: Currency can't be blank"}
		}
		if err := c.update(ctx, tx, "enable_banking_accounts", b.ID, r.now()); err != nil {
			return err
		}
		b.CurrentBalance, b.PendingTotal, b.Currency, b.BalanceEvidenceVerified = &currentRounded, pendingRounded, nextCurrency, verified
		written = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if written {
		i.captureSkippedCurrencyBalances(ctx, b, currency, skipped)
	}
	return true, nil
}

// splitBalancesByCurrency is split_balances_by_currency.
func splitBalancesByCurrency(balances []*Object, b *bankAccount) (*string, []*Object, []*Object) {
	var currencies []string
	seen := map[string]bool{}
	for _, balance := range balances {
		if currency := balanceCurrency(balance); currency != nil && !seen[*currency] {
			seen[*currency] = true
			currencies = append(currencies, *currency)
		}
	}
	if len(currencies) <= 1 {
		if len(currencies) == 0 {
			return nil, balances, nil
		}
		return &currencies[0], balances, nil
	}
	chosen := currencies[0]
	if payload, ok := b.RawPayload.(*Object); ok {
		if snapshot := parseCurrency(payload.Get("currency")); snapshot != nil && seen[*snapshot] {
			chosen = *snapshot
		}
	}
	var kept, skipped []*Object
	for _, balance := range balances {
		if currency := balanceCurrency(balance); currency != nil && *currency == chosen {
			kept = append(kept, balance)
		} else {
			skipped = append(skipped, balance)
		}
	}
	return &chosen, kept, skipped
}

func (i *importer) captureSkippedCurrencyBalances(ctx context.Context, b *bankAccount, currency *string, skipped []*Object) {
	var funded []any
	for _, balance := range skipped {
		amount := balanceAmountValue(balance)
		if blank(amount) || toD(amount).IsZero() {
			continue
		}
		funded = append(funded, NewObject().
			Set("currency", stringOrNil(balanceCurrency(balance))).
			Set("balance_type", balance.Get("balance_type")).
			Set("amount", rubyToS(amount)))
	}
	if len(funded) == 0 {
		return
	}
	r := i.r
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("enable_banking_account_id", b.ID).
		Set("uid", stringOrNil(b.UID)).
		Set("currency", stringOrNil(currency)).
		Set("other_balances", funded)
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync", Level: "info", Source: importerSource, FamilyID: &r.item.FamilyID,
		AccountProviderID: b.AccountProviderID, Metadata: metadata,
		Message: "Enable Banking account holds balances in other currencies; only the " + deref(currency) + " balance is used",
	})
}

func (i *importer) accountableType(b *bankAccount) string {
	if b.Account == nil {
		return ""
	}
	return b.Account.accountableType()
}

// pendingAdjusted is pending_adjusted?: an interim available or expected
// balance of an asset account.
func (i *importer) pendingAdjusted(b *bankAccount, balance *Object) bool {
	kind := normalizeBalanceType(balance.Get("balance_type"))
	return (availableBalanceTypes[kind] || expectedBalanceTypes[kind]) &&
		b.Account != nil && b.Account.AccountableID != nil && deref(b.Account.Classification) == "asset"
}

func (i *importer) pendingAdjustmentUnknown(b *bankAccount, balance *Object) bool {
	_, fetched := i.pendingRows[b.ID]
	return i.r.includePending && i.pendingAdjusted(b, balance) && !fetched
}

// pendingBalanceFlows is pending_balance_flows; false for nil.
func (i *importer) pendingBalanceFlows(b *bankAccount, balance *Object, countedOnly bool) ([]decimal.Decimal, bool) {
	if !i.pendingAdjusted(b, balance) {
		return nil, true
	}
	if !i.r.includePending {
		return nil, false
	}
	currency := balanceCurrency(balance)
	if currency == nil {
		currency = b.Currency
	}
	var flows []decimal.Decimal
	for _, tx := range i.pendingRows[b.ID] {
		txCurrency := parseCurrency(dig(tx, "transaction_amount", "currency"))
		if txCurrency == nil {
			txCurrency = parseCurrency(tx.Get("currency"))
		}
		if currency != nil && txCurrency != nil && *txCurrency != *currency {
			continue
		}
		amount, ok := signedTransactionAmount(tx)
		if !ok {
			continue
		}
		if unidentifiedHold(tx) {
			amount = amount.Abs()
		}
		flows = append(flows, amount)
	}
	if !countedOnly || !availableBalanceTypes[normalizeBalanceType(balance.Get("balance_type"))] {
		return flows, true
	}
	var positive []decimal.Decimal
	for _, flow := range flows {
		if flow.IsPositive() {
			positive = append(positive, flow)
		}
	}
	return positive, true
}

// pendingBalanceAdjustment is pending_balance_adjustment (0 and false for nil).
func (i *importer) pendingBalanceAdjustment(b *bankAccount, balance *Object) (decimal.Decimal, bool) {
	flows, known := i.pendingBalanceFlows(b, balance, true)
	total := decimal.Zero
	for _, flow := range flows {
		total = total.Add(flow)
	}
	return total, known
}

func (i *importer) preferAvailable(b *bankAccount) bool {
	return b.TreatBalanceAsAvailableCredit && i.accountableType(b) == "CreditCard"
}

// selectCurrentBalance is select_current_balance: the balance and the
// tiebreak stage ("" for none).
func (i *importer) selectCurrentBalance(ctx context.Context, balances []*Object, b *bankAccount, preferAvailable bool) (*Object, string, error) {
	byType := map[string][]*Object{}
	for _, balance := range balances {
		kind := normalizeBalanceType(balance.Get("balance_type"))
		byType[kind] = append(byType[kind], balance)
	}
	priority := balanceTypePriority
	if preferAvailable {
		priority = availableCreditBalanceTypePriority
	}
	for _, kind := range priority {
		normalized := normalizeBalanceType(kind)
		candidates := byType[normalized]
		if len(candidates) == 0 {
			continue
		}
		if periodBoundaryTypes[normalized] {
			newest := candidates[0]
			newestDate := dateOrZero(parseReferenceDate(newest.Get("reference_date")))
			for _, candidate := range candidates[1:] {
				if date := dateOrZero(parseReferenceDate(candidate.Get("reference_date"))); date.after(newestDate) {
					newest, newestDate = candidate, date
				}
			}
			creditCardDebt := !preferAvailable && i.accountableType(b) == "CreditCard"
			if fresher := freshBalance(newest, balances, creditCardDebt); fresher != nil {
				sameType := byType[normalizeBalanceType(fresher.Get("balance_type"))]
				fresherDate := balanceFreshnessDate(fresher)
				var sameDay []*Object
				for _, candidate := range sameType {
					if equalDatePtrs(balanceFreshnessDate(candidate), fresherDate) {
						sameDay = append(sameDay, candidate)
					}
				}
				chosen, stage, err := i.resolveSameTypeBalances(ctx, sameDay, b)
				if err != nil {
					return nil, "", err
				}
				if len(sameDay) != len(sameType) {
					stage = "fresher"
				}
				return chosen, stage, nil
			}
		}
		return i.resolveSameTypeBalances(ctx, candidates, b)
	}
	if len(balances) == 0 {
		return nil, "", nil
	}
	if len(balances) == 1 {
		return balances[0], "", nil
	}
	return balances[0], "first", nil
}

func dateOrZero(d *Date) Date {
	if d == nil {
		return Date{time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)}
	}
	return *d
}

func equalDatePtrs(a, b *Date) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.equal(*b)
}

// freshBalance is fresher_balance.
func freshBalance(boundary *Object, balances []*Object, creditCardDebt bool) *Object {
	reference := parseReferenceDate(boundary.Get("reference_date"))
	if reference == nil {
		return nil
	}
	types := freshnessBalanceTypes
	if kind := normalizeBalanceType(boundary.Get("balance_type")); kind == "clbd" || kind == "closingbooked" {
		types = closingBookedFreshnessTypes
	}
	if creditCardDebt {
		var kept []string
		for _, kind := range types {
			if !availableFreshnessTypes[kind] {
				kept = append(kept, kind)
			}
		}
		types = kept
	}
	var best *Object
	var bestDate Date
	bestRank := 0
	for _, balance := range balances {
		index := indexOf(types, normalizeBalanceType(balance.Get("balance_type")))
		if index < 0 {
			continue
		}
		date := balanceFreshnessDate(balance)
		if date == nil || !date.after(*reference) {
			continue
		}
		rank := -index
		if best == nil || date.after(bestDate) || (date.equal(bestDate) && rank > bestRank) {
			best, bestDate, bestRank = balance, *date, rank
		}
	}
	return best
}

// resolveSameTypeBalances is resolve_same_type_balances.
func (i *importer) resolveSameTypeBalances(ctx context.Context, candidates []*Object, b *bankAccount) (*Object, string, error) {
	if len(candidates) == 1 {
		return candidates[0], "", nil
	}
	var usable []*Object
	for _, balance := range candidates {
		if signedBalanceAmount(balance) != nil {
			usable = append(usable, balance)
		}
	}
	if len(usable) == 0 {
		return candidates[0], "", nil
	}
	if len(usable) == 1 {
		return usable[0], "", nil
	}
	same := true
	first := signedBalanceAmount(usable[0])
	for _, balance := range usable[1:] {
		if !signedBalanceAmount(balance).Equal(*first) {
			same = false
		}
	}
	if same {
		return usable[0], "", nil
	}
	chosen, stage, err := i.tiebreakSameTypeBalances(ctx, usable, b)
	if err != nil {
		return nil, "", err
	}
	if err := i.captureBalanceTiebreak(ctx, b, candidates, chosen, stage); err != nil {
		return nil, "", err
	}
	return chosen, stage, nil
}

func lowestBalance(candidates []*Object) *Object {
	lowest := candidates[0]
	for _, balance := range candidates[1:] {
		if signedBalanceAmount(balance).LessThan(*signedBalanceAmount(lowest)) {
			lowest = balance
		}
	}
	return lowest
}

func (i *importer) tiebreakSameTypeBalances(ctx context.Context, candidates []*Object, b *bankAccount) (*Object, string, error) {
	depository := i.accountableType(b) == "Depository"
	if depository {
		if winner := balanceByCreditLimit(candidates, b); winner != nil {
			return winner, "credit_limit", nil
		}
	}
	booked := i.bookedRawTransactions(b)
	if winner := i.balanceByLastCommittedTransaction(candidates, booked); winner != nil {
		return winner, "last_committed_transaction", nil
	}
	if !depository {
		return candidates[0], "first", nil
	}
	winner, stage, err := i.balanceByAnchor(ctx, candidates, b, booked)
	if err != nil || winner != nil {
		return winner, stage, err
	}
	return lowestBalance(candidates), "lowest", nil
}

func balanceByCreditLimit(candidates []*Object, b *bankAccount) *Object {
	if b.CreditLimit == nil || !b.CreditLimit.IsPositive() {
		return nil
	}
	low, high := *signedBalanceAmount(candidates[0]), *signedBalanceAmount(candidates[0])
	for _, balance := range candidates[1:] {
		amount := *signedBalanceAmount(balance)
		if amount.LessThan(low) {
			low = amount
		}
		if amount.GreaterThan(high) {
			high = amount
		}
	}
	if high.Sub(low).Sub(*b.CreditLimit).Abs().GreaterThan(balanceTiebreakTolerance) {
		return nil
	}
	return lowestBalance(candidates)
}

// rawTransactionDate is raw_transaction_date.
func (i *importer) rawTransactionDate(tx *Object) *Date {
	if blank(tx.Get("booking_date")) && blank(tx.Get("value_date")) && blank(tx.Get("transaction_date")) {
		return nil
	}
	date, err := transactionDate(tx, i.r.family.Timezone)
	if err != nil {
		return nil
	}
	return &date
}

func (i *importer) bookedRawTransactions(b *bankAccount) []*Object {
	var booked []*Object
	for _, tx := range b.rawTransactions() {
		if tx.Get("status") != "PDNG" && !truthy(tx.Get("_pending")) && !truthy(dig(tx, "extra", "enable_banking", "pending")) && !unidentifiedHold(tx) {
			booked = append(booked, tx)
		}
	}
	return booked
}

func (i *importer) balanceByLastCommittedTransaction(candidates, booked []*Object) *Object {
	references := make([]string, len(candidates))
	seen := map[string]bool{}
	for index, balance := range candidates {
		reference := presence(balance.Get("last_committed_transaction"))
		if reference == nil {
			return nil
		}
		key := rubyInspect(reference)
		if seen[key] {
			return nil
		}
		seen[key] = true
		references[index] = key
	}
	bookingDates := map[string]map[string]Date{}
	for _, tx := range booked {
		reference := presence(tx.Get("entry_reference"))
		date := i.rawTransactionDate(tx)
		if reference == nil || date == nil {
			continue
		}
		key := rubyInspect(reference)
		if bookingDates[key] == nil {
			bookingDates[key] = map[string]Date{}
		}
		bookingDates[key][date.String()] = *date
	}
	dates := make([]Date, len(candidates))
	for index, key := range references {
		set := bookingDates[key]
		if len(set) != 1 {
			return nil
		}
		for _, date := range set {
			dates[index] = date
		}
	}
	latest := dates[0]
	for _, date := range dates[1:] {
		if date.after(latest) {
			latest = date
		}
	}
	var newest []*Object
	for index, date := range dates {
		if date.equal(latest) {
			newest = append(newest, candidates[index])
		}
	}
	if len(newest) == 1 {
		return newest[0]
	}
	return nil
}

// balanceByAnchor is balance_by_anchor.
func (i *importer) balanceByAnchor(ctx context.Context, candidates []*Object, b *bankAccount, booked []*Object) (*Object, string, error) {
	r := i.r
	if !b.BalanceVerified || b.Account == nil {
		return nil, "", nil
	}
	anchor, err := currentAnchorValuation(ctx, r.pool, b.Account.ID)
	if err != nil || anchor == nil {
		return nil, "", err
	}
	if b.AccountProviderCreatedAt == nil || anchor.UpdatedAt.Before(*b.AccountProviderCreatedAt) {
		return nil, "", nil
	}
	if b.AnchorPendingTotal != nil && b.AnchorPendingTotal.IsPositive() {
		return nil, "", nil
	}
	anchorDate := anchor.Date
	today := r.today()
	later, all := decimal.Zero, decimal.Zero
	type dated struct {
		date Date
		tx   *Object
	}
	var flows []dated
	for _, tx := range booked {
		date := i.rawTransactionDate(tx)
		if date == nil {
			return nil, "", nil
		}
		flows = append(flows, dated{*date, tx})
	}
	for _, flow := range flows {
		if flow.date.before(anchorDate) || flow.date.after(today) {
			continue
		}
		amount, ok := signedTransactionAmount(flow.tx)
		if !ok {
			return nil, "", nil
		}
		if flow.date.after(anchorDate) {
			later = later.Add(amount)
		}
		all = all.Add(amount)
	}
	adjustment, _ := i.pendingBalanceAdjustment(b, candidates[0])
	if b.AnchorPendingTotal == nil && !adjustment.IsZero() {
		return nil, "", nil
	}
	expected := anchor.Amount.Sub(adjustment)
	closest := matchingBalances(candidates, expected.Sub(later))
	if len(closest) == 0 {
		return nil, "", nil
	}
	other := matchingBalances(candidates, expected.Sub(all))
	if len(other) != len(closest) {
		return nil, "", nil
	}
	for index := range closest {
		if !rubyEqual(closest[index], other[index]) {
			return nil, "", nil
		}
	}
	if len(closest) == 1 {
		return closest[0], "anchor", nil
	}
	var times []time.Time
	for _, balance := range closest {
		value := balance.Get("last_change_date_time")
		if blank(value) {
			return nil, "", nil
		}
		parsed, err := zoneParse(rubyToS(value), r.loc)
		if err != nil {
			return nil, "", nil
		}
		times = append(times, parsed)
	}
	newestTime := times[0]
	for _, t := range times[1:] {
		if t.After(newestTime) {
			newestTime = t
		}
	}
	var newest []*Object
	for index, t := range times {
		if t.Equal(newestTime) {
			newest = append(newest, closest[index])
		}
	}
	if len(newest) == 1 {
		return newest[0], "anchor_timestamp", nil
	}
	return nil, "", nil
}

func matchingBalances(candidates []*Object, expected decimal.Decimal) []*Object {
	var out []*Object
	for _, balance := range candidates {
		if signedBalanceAmount(balance).Sub(expected).Abs().LessThanOrEqual(balanceTiebreakTolerance) {
			out = append(out, balance)
		}
	}
	return out
}

// captureBalanceTiebreak is capture_balance_tiebreak_debug_log.
func (i *importer) captureBalanceTiebreak(ctx context.Context, b *bankAccount, candidates []*Object, chosen *Object, stage string) error {
	r := i.r
	amountKey := func(balance *Object) string {
		if amount := signedBalanceAmount(balance); amount != nil {
			return bigDecimalF(*amount)
		}
		return ""
	}
	var keys []any
	var sortedKeys []string
	for _, balance := range candidates {
		sortedKeys = append(sortedKeys, amountKey(balance))
	}
	sort.Strings(sortedKeys)
	for _, key := range sortedKeys {
		keys = append(keys, key)
	}
	sum := sha256.Sum256([]byte(encodeJSON([]any{stage, amountKey(chosen), keys}, true)))
	fingerprint := hex.EncodeToString(sum[:])
	if b.AccountProviderID != nil {
		var last *string
		err := r.pool.QueryRow(ctx, `SELECT metadata ->> 'fingerprint' FROM debug_log_entries
			WHERE account_provider_id = $1 AND category = 'provider_sync_warning' AND source = $2
			ORDER BY created_at DESC, id DESC LIMIT 1`, *b.AccountProviderID, importerSource).Scan(&last)
		if err != nil && !isNoRows(err) {
			return err
		}
		if last != nil && *last == fingerprint {
			return nil
		}
	}
	chosenIndex := any(nil)
	var rows []any
	for index, balance := range candidates {
		if chosenIndex == nil && rubyEqual(balance, chosen) {
			chosenIndex = intNumber(index)
		}
		rows = append(rows, NewObject().
			Set("amount", balanceAmountValue(balance)).
			Set("currency", stringOrNil(balanceCurrency(balance))).
			Set("credit_debit_indicator", balance.Get("credit_debit_indicator")).
			Set("last_change_date_time", balance.Get("last_change_date_time")).
			Set("reference_date", balance.Get("reference_date")).
			Set("last_committed_transaction", present(balance.Get("last_committed_transaction"))))
	}
	var creditLimit any
	if b.CreditLimit != nil {
		creditLimit = bigDecimalF(*b.CreditLimit)
	}
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("enable_banking_account_id", b.ID).
		Set("balance_type", chosen.Get("balance_type")).
		Set("stage", stage).
		Set("fingerprint", fingerprint).
		Set("chosen_index", chosenIndex).
		Set("previous_balance_verified", b.BalanceVerified).
		Set("credit_limit", creditLimit).
		Set("candidates", rows)
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync_warning", Level: "warn", Source: importerSource, FamilyID: &r.item.FamilyID,
		AccountProviderID: b.AccountProviderID, Metadata: metadata,
		Message: "Enable Banking reported the same balance type more than once; resolved by " + stage,
	})
	return nil
}

// markBalanceUnavailable is mark_balance_unavailable.
func (i *importer) markBalanceUnavailable(ctx context.Context, b *bankAccount) error {
	if err := updateColumns(ctx, i.r.pool, "enable_banking_accounts", b.ID, []string{"current_balance", "updated_at"}, nil, i.r.now()); err != nil {
		return err
	}
	b.CurrentBalance = nil
	return nil
}

func (i *importer) captureBalanceSyncError(ctx context.Context, b *bankAccount, failure error) {
	r := i.r
	var previous any
	if b.CurrentBalance != nil {
		previous = bigDecimalF(*b.CurrentBalance)
	}
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("enable_banking_account_id", b.ID).
		Set("uid", stringOrNil(b.UID)).
		Set("api_account_id", b.apiAccountID()).
		Set("previous_current_balance", previous).
		Set("error_class", rubyErrorClass(failure)).
		Set("error_message", sanitizedErrorMessage(failure))
	var providerErr *enablebanking.Error
	if errors.As(failure, &providerErr) {
		metadata.Set("error_type", providerErr.Type)
		metadata.Set("provider_error", sanitizedProviderError(providerErr))
	}
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync_error", Level: "warn", Source: importerSource, FamilyID: &r.item.FamilyID,
		AccountProviderID: b.AccountProviderID, Metadata: metadata,
		Message: "Failed to fetch Enable Banking balance; keeping previous balance and continuing transaction sync",
	})
}

// sanitizedErrorMessage is sanitized_error_message.
func sanitizedErrorMessage(err error) string {
	var providerErr *enablebanking.Error
	if !errors.As(err, &providerErr) {
		return err.Error()
	}
	metadata := sanitizedProviderError(providerErr)
	for _, key := range []string{"message", "error", "error_type"} {
		if value := metadata.Get(key); present(value) {
			return rubyToS(value)
		}
	}
	return providerErr.Type
}
