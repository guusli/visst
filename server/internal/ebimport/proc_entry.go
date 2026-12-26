package ebimport

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

var referenceLine = regexp.MustCompile(`(?i)^(?:ref(?:erence|erens)?|invoice|faktura|ocr)\b\.?\s*(?:no\.?|nr\.?|number)?\s*[:#]?\s*([\w/-]+)$`)

const minKnownMerchantMatchLength = 3

// entryBatch is what EnableBankingAccount::Transactions::Processor shares
// between the rows of one account's batch.
type entryBatch struct {
	bank                *bankAccount
	account             *account
	adapter             *importAdapter
	knownMerchantNames  []string
	identifierlessIDs   map[string]bool
	excludedExternalIDs map[string]bool
	pendingExternalIDs  map[string]bool
	timezone            *string
}

// entryProc is one EnableBankingEntry::Processor.
type entryProc struct {
	batch      *entryBatch
	data       *Object
	externalID *string

	merchantDone bool
	merchantID   *string
	holderNames  []string
	holderDone   bool
}

// process is EnableBankingEntry::Processor#process.
func (p *entryProc) process(ctx context.Context) (*entryRec, error) {
	safeID := "unknown"
	if p.externalID != nil {
		safeID = *p.externalID
	} else if id := computeExternalID(p.data); id != nil {
		safeID = *id
	}
	if err := p.claimIdentifierlessPredecessor(ctx); err != nil {
		return nil, err
	}
	skips := p.batch.adapter.skipped
	hold := unidentifiedHold(p.data)
	firstHoldImport := false
	if hold {
		exists, err := p.entryExists(ctx, safeID)
		if err != nil {
			return nil, err
		}
		firstHoldImport = !exists
	}
	settled := settledPendingExternalID(p.data, p.batch.pendingExternalIDs, p.externalID)

	args, err := p.importArgs(ctx, settled)
	if err != nil {
		return nil, err
	}
	entry, err := p.batch.adapter.importTransaction(ctx, args)
	if err != nil {
		var argErr *argumentError
		if errors.As(err, &argErr) {
			return nil, err
		}
		var invalid *validationError
		if errors.As(err, &invalid) {
			return nil, fmt.Errorf("Failed to import transaction: %w", err)
		}
		return nil, fmt.Errorf("Unexpected error importing transaction: %w", err)
	}
	if p.batch.adapter.skipped == skips {
		if err := p.storeEntryReference(ctx, entry); err != nil {
			return nil, err
		}
	}
	if firstHoldImport && entry != nil {
		p.captureHoldDiagnostic(ctx, entry, safeID, args)
	}
	if entry != nil && settled != nil {
		delete(p.batch.pendingExternalIDs, *settled)
	}
	return entry, nil
}

// importArgs evaluates import_transaction's arguments in Ruby's order.
func (p *entryProc) importArgs(ctx context.Context, settled *string) (importArgs, error) {
	externalID := p.externalID
	if externalID == nil {
		externalID = computeExternalID(p.data)
	}
	if externalID == nil {
		return importArgs{}, &argumentError{"Enable Banking transaction missing required identifier (transaction_id, entry_reference, or identifiable content)"}
	}
	amount, err := p.amount()
	if err != nil {
		return importArgs{}, err
	}
	currency := p.currency()
	date, err := p.date()
	if err != nil {
		return importArgs{}, err
	}
	name := p.name()
	merchantID, err := p.merchant(ctx)
	if err != nil {
		return importArgs{}, err
	}
	plainMatch, err := p.plainSiblingPendingMatch(ctx, date, amount, currency)
	if err != nil {
		return importArgs{}, err
	}
	args := importArgs{
		ExternalID:     *externalID,
		Amount:         amount,
		Currency:       currency,
		Date:           date,
		Name:           name,
		Source:         "enable_banking",
		MerchantID:     merchantID,
		Notes:          p.notes(),
		Extra:          p.extra(),
		AllowHeuristic: !plainMatch,
	}
	if settled != nil && *settled != *externalID {
		args.PendingTransactionID = settled
	}
	return args, nil
}

func (p *entryProc) entryExists(ctx context.Context, externalID string) (bool, error) {
	var exists bool
	err := p.batch.adapter.r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE account_id = $1 AND source = 'enable_banking' AND external_id = $2)`,
		p.batch.account.ID, externalID).Scan(&exists)
	return exists, err
}

func (p *entryProc) cdi() any { return p.data.Get("credit_debit_indicator") }

// amount is amount_value: DBIT positive, CRDT negative, a hold always
// positive.
func (p *entryProc) amount() (decimal.Decimal, error) {
	txAmount := p.data.Get("transaction_amount")
	var raw any
	if object, ok := txAmount.(*Object); ok {
		raw = object.Get("amount")
	}
	raw = or(raw, p.data.Get("amount"), "0")
	var absolute decimal.Decimal
	switch v := raw.(type) {
	case string, Number:
		d, ok := bigDecimal(v)
		if !ok {
			return decimal.Decimal{}, &argumentError{fmt.Sprintf("invalid value for BigDecimal(): %s", rubyInspect(v))}
		}
		absolute = d.Abs()
	default:
		absolute = decimal.Zero
	}
	if unidentifiedHold(p.data) {
		return absolute, nil
	}
	if p.cdi() == "CRDT" {
		return absolute.Neg(), nil
	}
	return absolute, nil
}

// currency is #currency.
func (p *entryProc) currency() string {
	if object, ok := p.data.Get("transaction_amount").(*Object); ok {
		if c := parseCurrency(object.Get("currency")); c != nil {
			return *c
		}
	}
	if c := parseCurrency(p.data.Get("currency")); c != nil {
		return *c
	}
	if p.batch.account.Currency != nil {
		return *p.batch.account.Currency
	}
	return "EUR"
}

// date is #date.
func (p *entryProc) date() (Date, error) {
	date, err := transactionDate(p.data, p.batch.timezone)
	if err != nil {
		value := or(p.data.Get("booking_date"), p.data.Get("value_date"), p.data.Get("transaction_date"))
		return Date{}, &argumentError{"Unable to parse transaction date: " + rubyInspect(value)}
	}
	return date, nil
}

// counterpartyName is counterparty_name.
func (p *entryProc) counterpartyName() any {
	if p.cdi() == "CRDT" {
		return firstPresent(dig(p.data, "debtor", "name"), p.data.Get("debtor_name"))
	}
	return firstPresent(dig(p.data, "creditor", "name"), p.data.Get("creditor_name"))
}

func technicalCardCounterparty(value any) bool {
	return cardRemittanceID.MatchString(rubyStrip(rubyToS(value)))
}

// name is #name.
func (p *entryProc) name() string {
	if unidentifiedHold(p.data) {
		return holdTransactionName
	}
	counterparty := p.counterpartyName()
	if present(counterparty) && !technicalCardCounterparty(counterparty) {
		return rubyToS(counterparty)
	}
	if technicalCardCounterparty(counterparty) {
		if remittance := p.primaryRemittance(); present(remittance) {
			return truncate(remittance, 100, "...")
		}
	}
	description := presence(dig(p.data, "bank_transaction_code", "description"))
	if payee, ok := p.descriptiveRemittanceName(); ok {
		payee = truncate(payee, 100, "...")
		if description == nil || strings.EqualFold(payee, rubyToS(description)) {
			return payee
		}
		return payee + " - " + rubyToS(description)
	}
	if description != nil {
		return rubyToS(description)
	}
	if remittance := p.primaryRemittance(); present(remittance) {
		return truncate(remittance, 100, "...")
	}
	if p.cdi() == "CRDT" {
		return "Incoming Transfer"
	}
	return "Outgoing Transfer"
}

// truncate is String#truncate(length, omission:).
func truncate(s string, length int, omission string) string {
	if utf8.RuneCountInString(s) <= length {
		return s
	}
	runes := []rune(s)
	stop := length - utf8.RuneCountInString(omission)
	if stop < 0 {
		stop = 0
	}
	return string(runes[:stop]) + omission
}

// rubyStrip is String#strip: ASCII whitespace and NUL.
func rubyStrip(s string) string {
	return strings.Trim(s, " \t\n\v\f\r\x00")
}

// remittanceLines is remittance_information_lines.
func (p *entryProc) remittanceLines() []string {
	var lines []string
	for _, value := range arrayWrap(p.data.Get("remittance_information")) {
		line := rubyStrip(walletPrefix.ReplaceAllString(rubyStrip(rubyToS(value)), ""))
		line = rubyStrip(cardTransactionPrefix.ReplaceAllString(line, ""))
		if !blankString(line) {
			lines = append(lines, line)
		}
	}
	return lines
}

// primaryRemittance is primary_remittance_information ("" for nil).
func (p *entryProc) primaryRemittance() string {
	lines := p.remittanceLines()
	if len(lines) == 0 {
		return ""
	}
	descriptive := lines[0]
	for _, line := range lines {
		if !technicalRemittanceLine(line) {
			descriptive = line
			break
		}
	}
	cleaned := stripPaymentProcessorPrefix(descriptive)
	if p.accountHolderName(cleaned) {
		return cleaned
	}
	if known, ok := p.matchedKnownMerchantName(descriptive); ok {
		return known
	}
	return cleaned
}

// descriptiveRemittanceName is descriptive_remittance_name.
func (p *entryProc) descriptiveRemittanceName() (string, bool) {
	for _, value := range p.remittanceLines() {
		line := stripPaymentProcessorPrefix(value)
		if technicalRemittanceLine(line) || maskedCardText(line) || p.accountHolderName(line) {
			continue
		}
		if known, ok := p.matchedKnownMerchantName(line); ok {
			return known, true
		}
		if descriptiveRemittance(line) {
			return line, true
		}
	}
	return "", false
}

// descriptiveRemittance is descriptive_remittance?.
func descriptiveRemittance(value string) bool {
	if m := referenceLine.FindStringSubmatch(value); m != nil && strings.ContainsAny(m[1], "0123456789") {
		return false
	}
	if spacedMaskedCard.MatchString(value) {
		return false
	}
	letters := 0
	for _, c := range value {
		if unicode.IsLetter(c) {
			letters++
		}
	}
	return letters >= 3
}

// stripPaymentProcessorPrefix is strip_payment_processor_prefix.
func stripPaymentProcessorPrefix(value string) string {
	if blankString(value) {
		return value
	}
	stripped := rubyStrip(paymentProcessorPrefix.ReplaceAllString(value, ""))
	if blankString(stripped) {
		return value
	}
	return stripped
}

// matchedKnownMerchantName is matched_known_merchant_name: the longest
// known name found as a whole word, case-insensitively.
func (p *entryProc) matchedKnownMerchantName(line string) (string, bool) {
	best, found := "", false
	for _, name := range p.batch.knownMerchantNames {
		if utf8.RuneCountInString(name) < minKnownMerchantMatchLength || p.accountHolderName(name) {
			continue
		}
		if !wholeWordMatch(line, name) {
			continue
		}
		if !found || utf8.RuneCountInString(name) > utf8.RuneCountInString(best) {
			best, found = name, true
		}
	}
	return best, found
}

func isWordRune(c rune) bool { return c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c) }

// wholeWordMatch is line =~ /(?<![[:alnum:]_])name(?![[:alnum:]_])/i.
func wholeWordMatch(line, name string) bool {
	re, err := regexp.Compile(`(?i)` + regexp.QuoteMeta(name))
	if err != nil {
		return false
	}
	for start := 0; start <= len(line); {
		loc := re.FindStringIndex(line[start:])
		if loc == nil {
			return false
		}
		from, to := start+loc[0], start+loc[1]
		before, _ := utf8.DecodeLastRuneInString(line[:from])
		after, _ := utf8.DecodeRuneInString(line[to:])
		if (from == 0 || !isWordRune(before)) && (to == len(line) || !isWordRune(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(line[from:])
		if size == 0 {
			return false
		}
		start = from + size
	}
	return false
}

// accountHolderName is account_holder_name?.
func (p *entryProc) accountHolderName(name string) bool {
	for _, holder := range p.accountHolderNames() {
		if strings.EqualFold(holder, name) {
			return true
		}
	}
	return false
}

func (p *entryProc) accountHolderNames() []string {
	if p.holderDone {
		return p.holderNames
	}
	p.holderDone = true
	side := "debtor"
	if p.cdi() == "CRDT" {
		side = "creditor"
	}
	var payloadName any
	if payload, ok := p.batch.bank.RawPayload.(*Object); ok {
		payloadName = payload.Get("name")
	}
	for _, value := range []any{payloadName, partyName(p.data, side), p.data.Get(side + "_name")} {
		if text := rubyStrip(rubyToS(value)); !blankString(text) {
			p.holderNames = append(p.holderNames, text)
		}
	}
	return p.holderNames
}

// merchantNameCandidate is merchant_name_candidate ("" for nil).
func (p *entryProc) merchantNameCandidate() string {
	counterparty := rubyStrip(rubyToS(p.counterpartyName()))
	if !blankString(counterparty) && !technicalCardCounterparty(counterparty) {
		return counterparty
	}
	remittance := p.primaryRemittance()
	if blankString(remittance) || p.accountHolderName(remittance) {
		return ""
	}
	if technicalCardCounterparty(counterparty) {
		return truncate(remittance, 100, "")
	}
	for _, name := range p.batch.knownMerchantNames {
		if name == remittance {
			return remittance
		}
	}
	return ""
}

// merchant is #merchant: the ProviderMerchant's id, nil when there is none
// (or creating it failed validation).
func (p *entryProc) merchant(ctx context.Context) (*string, error) {
	if unidentifiedHold(p.data) {
		return nil, nil
	}
	name := p.merchantNameCandidate()
	if blankString(name) {
		return nil, nil
	}
	if p.merchantDone {
		return p.merchantID, nil
	}
	id, err := p.batch.adapter.r.findOrCreateMerchant(ctx, "enable_banking_merchant_"+md5Hex(strings.ToLower(name)), name)
	if err != nil {
		return nil, err
	}
	p.merchantDone, p.merchantID = id != nil, id
	return id, nil
}

// notes is #notes.
func (p *entryProc) notes() *string {
	var parts []string
	switch remittance := p.data.Get("remittance_information").(type) {
	case []any:
		anyTruthy := false
		lines := make([]string, len(remittance))
		for i, line := range remittance {
			anyTruthy = anyTruthy || truthy(line)
			lines[i] = rubyToS(line)
		}
		if anyTruthy {
			parts = append(parts, strings.Join(lines, "\n"))
		}
	case string:
		if !blankString(remittance) {
			parts = append(parts, remittance)
		}
	}
	if note := p.data.Get("note"); present(note) {
		parts = append(parts, rubyToS(note))
	}
	joined := strings.Join(parts, "\n\n")
	if blankString(joined) {
		return nil
	}
	return &joined
}

// extra is #extra.
func (p *entryProc) extra() *Object {
	eb := NewObject()
	if present(p.data.Get("exchange_rate")) {
		eb.Set("fx_rate", dig(p.data, "exchange_rate", "exchange_rate"))
		eb.Set("fx_unit_currency", dig(p.data, "exchange_rate", "unit_currency"))
		eb.Set("fx_instructed_amount", dig(p.data, "exchange_rate", "instructed_amount", "amount"))
	}
	if mcc := p.data.Get("merchant_category_code"); present(mcc) {
		eb.Set("merchant_category_code", mcc)
	}
	if pendingPayload(p.data) {
		eb.Set("pending", true)
	}
	compact := NewObject()
	for _, key := range eb.Keys() {
		if value := eb.Get(key); value != nil {
			compact.Set(key, value)
		}
	}
	if compact.Len() == 0 {
		return nil
	}
	return NewObject().Set("enable_banking", compact)
}

// plainSiblingPendingMatch is plain_sibling_pending_match?.
func (p *entryProc) plainSiblingPendingMatch(ctx context.Context, date Date, amount decimal.Decimal, currency string) (bool, error) {
	plainID := computeExternalID(p.data)
	if p.externalID == nil || equalPtr(p.externalID, plainID) {
		return false, nil
	}
	a := p.batch.adapter
	db := a.r.pool
	if plainID == nil {
		return false, nil
	}
	plain, err := loadEntry(ctx, db, `e.account_id = $1 AND e.source = 'enable_banking' AND e.external_id = $2`, a.account.ID, *plainID)
	if err != nil || plain == nil || !plain.isTransaction() || !plain.tx.pending() {
		return false, err
	}
	scheduled, err := a.findScheduledTransaction(ctx, db, date, amount, currency)
	if err != nil || scheduled != nil {
		return false, err
	}
	duplicate, err := a.findDuplicateTransaction(ctx, db, date, amount, currency)
	if err != nil || duplicate != nil {
		return false, err
	}
	match, err := a.findPendingTransaction(ctx, db, date, amount, currency, "enable_banking")
	if err != nil || match == nil {
		return false, err
	}
	return match.ID == plain.ID, nil
}

// storeEntryReference is store_entry_reference.
func (p *entryProc) storeEntryReference(ctx context.Context, entry *entryRec) error {
	reference := rubyToS(p.data.Get("entry_reference"))
	if blankString(reference) || blank(p.data.Get("transaction_id")) || pendingPayload(p.data) || entry == nil || !entry.isTransaction() {
		return nil
	}
	if equalPtr(entry.tx.ProviderEntryReference, &reference) {
		return nil
	}
	_, err := p.batch.adapter.r.pool.Exec(ctx, `UPDATE transactions SET provider_entry_reference = $2 WHERE id = $1`, entry.tx.ID, reference)
	if err != nil {
		return fmt.Errorf("store entry reference: %w", err)
	}
	entry.tx.ProviderEntryReference = &reference
	entry.tx.orig.ProviderEntryReference = &reference
	return nil
}

// captureHoldDiagnostic is capture_unidentified_hold_diagnostic.
func (p *entryProc) captureHoldDiagnostic(ctx context.Context, entry *entryRec, externalID string, args importArgs) {
	r := p.batch.adapter.r
	var rawAmount any
	if object, ok := p.data.Get("transaction_amount").(*Object); ok {
		rawAmount = object.Get("amount")
	}
	rawAmount = or(rawAmount, p.data.Get("amount"))
	metadata := NewObject()
	metadata.Set("external_id", externalID)
	metadata.Set("entry_id", entry.ID)
	metadata.Set("raw_amount", rubyToS(rawAmount))
	metadata.Set("credit_debit_indicator", p.cdi())
	metadata.Set("sign_inverted", p.cdi() == "CRDT")
	metadata.Set("amount", bigDecimalF(args.Amount))
	metadata.Set("currency", args.Currency)
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category:          "provider_sync",
		Level:             "warn",
		Message:           holdDiagnosticMessage,
		Source:            "EnableBankingEntry::Processor",
		FamilyID:          &p.batch.account.FamilyID,
		AccountID:         &p.batch.account.ID,
		AccountProviderID: p.batch.bank.AccountProviderID,
		Metadata:          metadata,
	})
}

// claimIdentifierlessPredecessor is claim_identifierless_predecessor!.
func (p *entryProc) claimIdentifierlessPredecessor(ctx context.Context) error {
	if identifierless(p.data) || pendingPayload(p.data) {
		return nil
	}
	incoming := p.externalID
	if incoming == nil {
		incoming = computeExternalID(p.data)
	}
	if incoming == nil || blankString(*incoming) {
		return nil
	}
	contentID := contentExternalID(p.data)
	if contentID == nil || !p.batch.identifierlessIDs[*contentID] {
		return nil
	}
	exists, err := p.entryExists(ctx, *incoming)
	if err != nil || exists {
		return err
	}
	r := p.batch.adapter.r
	var predecessorID string
	err = r.pool.QueryRow(ctx, `SELECT id FROM entries WHERE account_id = $1 AND source = 'enable_banking' AND external_id = $2 LIMIT 1`,
		p.batch.account.ID, *contentID).Scan(&predecessorID)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	claimed := false
	err = inTx(ctx, r.pool, func(tx pgx.Tx) error {
		locked, err := loadEntries(ctx, tx, `e.id = $1 FOR UPDATE OF e`, predecessorID)
		if err != nil || len(locked) == 0 || !equalPtr(locked[0].ExternalID, contentID) {
			return err
		}
		predecessor := locked[0]
		if _, err := tx.Exec(ctx, `UPDATE entries SET external_id = $2 WHERE id = $1`, predecessor.ID, *incoming); err != nil {
			return fmt.Errorf("re-key predecessor: %w", err)
		}
		if predecessor.isTransaction() {
			extra := predecessor.tx.Extra
			if extra == nil {
				extra = NewObject()
			}
			recorded := rubyArray(extra.Get(supersededIDsKey))
			for _, id := range recorded {
				if id == *contentID {
					claimed = true
					return nil
				}
			}
			updated := extra.Merge(NewObject().Set(supersededIDsKey, append(append([]any(nil), recorded...), *contentID)))
			if _, err := tx.Exec(ctx, `UPDATE transactions SET extra = $2 WHERE id = $1`, predecessor.tx.ID, jsonArg(updated)); err != nil {
				return fmt.Errorf("record superseded id: %w", err)
			}
		}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return err
	}
	delete(p.batch.identifierlessIDs, *contentID)
	p.batch.excludedExternalIDs[*contentID] = true
	return nil
}

// rubyArray is Kernel#Array.
func rubyArray(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	case *Object:
		var pairs []any
		for _, key := range v.Keys() {
			pairs = append(pairs, []any{key, v.Get(key)})
		}
		return pairs
	}
	return []any{v}
}
