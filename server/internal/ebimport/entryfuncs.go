package ebimport

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/balance"
)

// The class methods of EnableBankingEntry::Processor (and its
// CardAuthorizationHold concern) that the importer shares with the entry
// processor.

const (
	contentIDPrefix       = "enable_banking_content_"
	supersededIDsKey      = "superseded_external_ids"
	holdTransactionName   = "Card Authorization Hold"
	holdDiagnosticMessage = "Unidentified card authorization hold imported as a pending expense"
)

var (
	uuidPattern            = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	maskedCardDescriptor   = regexp.MustCompile(`^\d{4,6}[xX*]{4,8}\d{4}(?:\s+\d+)?$`)
	walletPrefix           = regexp.MustCompile(`(?i)^(?:apple|google|samsung)\s+pay\s*:\s*`)
	cardRemittanceID       = regexp.MustCompile(`(?i)^CARD-\d+$`)
	cardTransactionPrefix  = regexp.MustCompile(`(?i)^Card transaction of\s+[\d.,]+\s+[A-Z]{3}\s+issued by\s+`)
	technicalTerminalLine  = regexp.MustCompile(`(?i)^(POS|ATM)\s+\d+[.,]\d{2}\b.*\d{1,2}[./]\d{1,2}\.?\s+\d{2}:\d{2}$`)
	paymentProcessorPrefix = regexp.MustCompile(`(?i)^(SUMUP|SQ|IZETTLE|ZETTLE|PAYPAL)\s*\*\s*`)
	spacedMaskedCard       = regexp.MustCompile(`(?i)^\d{4,6}\s+[x*]{4,8}\s+\d{4}$`)
)

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// computeExternalID is compute_external_id: enable_banking_<transaction_id
// or entry_reference>, else a hash of the content, else nil.
func computeExternalID(data *Object) *string {
	if id := firstPresent(data.Get("transaction_id"), data.Get("entry_reference")); id != nil {
		return ptr("enable_banking_" + rubyToS(id))
	}
	content := strings.Join([]string{
		rubyToS(firstPresent3(data.Get("booking_date"), data.Get("value_date"), data.Get("transaction_date"))),
		rubyToS(presentOr(dig(data, "transaction_amount", "amount"), data.Get("amount"))),
		rubyToS(presentOr(dig(data, "transaction_amount", "currency"), data.Get("currency"))),
		rubyToS(data.Get("credit_debit_indicator")),
		rubyToS(presentOr(dig(data, "creditor", "name"), data.Get("creditor_name"))),
		rubyToS(presentOr(dig(data, "debtor", "name"), data.Get("debtor_name"))),
		remittanceKey(data.Get("remittance_information")),
	}, "\x1f")
	if blankString(strings.ReplaceAll(content, "\x1f", "")) {
		return nil
	}
	return ptr(contentIDPrefix + md5Hex(content))
}

// firstPresent3 is `a.presence || b.presence || c` (the last one as it is).
func firstPresent3(a, b, c any) any {
	if present(a) {
		return a
	}
	if present(b) {
		return b
	}
	return c
}

// presentOr is `a.presence || b`.
func presentOr(a, b any) any {
	if present(a) {
		return a
	}
	return b
}

// remittanceKey is the remittance part of the content key: an array's
// lines, nils dropped, sorted and joined by |.
func remittanceKey(remittance any) string {
	lines, ok := remittance.([]any)
	if !ok {
		return rubyToS(remittance)
	}
	var parts []string
	for _, line := range lines {
		if line != nil {
			parts = append(parts, rubyToS(line))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "|")
}

// identifierless is identifierless?: neither transaction_id nor entry_reference.
func identifierless(data *Object) bool {
	return blank(data.Get("transaction_id")) && blank(data.Get("entry_reference"))
}

// contentExternalID is content_external_id.
func contentExternalID(data *Object) *string {
	return computeExternalID(data.Except("transaction_id", "entry_reference"))
}

// partyName is party_name(data, key).
func partyName(data *Object, key string) any {
	var nested any
	switch value := data.Get(key).(type) {
	case *Object:
		nested = value.Get("name")
	case string:
		nested = value
	}
	if present(nested) {
		return nested
	}
	return presence(data.Get(key + "_name"))
}

// technicalRemittanceLine is technical_remittance_line?.
func technicalRemittanceLine(value any) bool {
	line := strings.TrimSpace(rubyToS(value))
	return cardRemittanceID.MatchString(line) || technicalTerminalLine.MatchString(line)
}

func maskedCardText(value any) bool {
	return maskedCardDescriptor.MatchString(strings.TrimSpace(rubyToS(value)))
}

// unidentifiedHold is unidentified_hold?: no identifiers, no counterparty
// and a masked card descriptor.
func unidentifiedHold(data *Object) bool {
	if !identifierless(data) || partyName(data, "creditor") != nil {
		return false
	}
	if data.Get("credit_debit_indicator") == "CRDT" && partyName(data, "debtor") != nil {
		return false
	}
	return maskedCardDescriptorData(data)
}

// maskedCardDescriptorData is masked_card_descriptor?.
func maskedCardDescriptorData(data *Object) bool {
	remittance := data.Get("remittance_information")
	if present(remittance) {
		var descriptive []string
		for _, line := range arrayWrap(remittance) {
			text := strings.TrimSpace(walletPrefix.ReplaceAllString(strings.TrimSpace(rubyToS(line)), ""))
			if !blankString(text) && !technicalRemittanceLine(text) {
				descriptive = append(descriptive, text)
			}
		}
		if len(descriptive) > 0 {
			for _, line := range descriptive {
				if !maskedCardText(line) {
					return false
				}
			}
			return true
		}
	}
	return maskedCardText(dig(data, "bank_transaction_code", "description"))
}

// arrayWrap is Array.wrap.
func arrayWrap(v any) []any {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		return v
	}
	return []any{v}
}

// pendingPayload is pending_payload?.
func pendingPayload(data *Object) bool {
	return data.Get("_pending") == true || unidentifiedHold(data)
}

// settledPendingExternalID is settled_pending_external_id.
func settledPendingExternalID(data *Object, pending map[string]bool, externalID *string) *string {
	if len(pending) == 0 || pendingPayload(data) {
		return nil
	}
	candidates := []*string{externalID}
	if externalID == nil {
		candidates[0] = computeExternalID(data)
	}
	if reference := presence(data.Get("entry_reference")); reference != nil {
		candidates = append(candidates, ptr("enable_banking_"+rubyToS(reference)))
	}
	for _, candidate := range candidates {
		if candidate != nil && pending[*candidate] {
			return candidate
		}
	}
	return nil
}

var errInvalidDate = errors.New("invalid date")

// transactionDate is transaction_date(data, timezone): booking, value or
// transaction date, a timestamp read in the family's zone.
func transactionDate(data *Object, timezone *string) (Date, error) {
	value := or(data.Get("booking_date"), data.Get("value_date"), data.Get("transaction_date"))
	switch v := value.(type) {
	case string:
		if strings.ContainsAny(v, "T:") {
			t, err := rubyTimeParse(v)
			if err != nil {
				return Date{}, err
			}
			return dateInZone(t, timezone)
		}
		return rubyDateParse(v)
	case Number:
		f := v.float()
		if math.IsNaN(f) {
			return Date{}, errInvalidDate
		}
		seconds, fraction := math.Modf(f)
		return dateInZone(time.Unix(int64(seconds), int64(fraction*1e9)), timezone)
	}
	return Date{}, fmt.Errorf("%w: %s", errInvalidDate, rubyInspect(value))
}

// dateInZone is time.in_time_zone(timezone).to_date; a nil zone keeps the
// time's own offset.
func dateInZone(t time.Time, timezone *string) (Date, error) {
	if timezone == nil {
		return newDate(t), nil
	}
	loc, err := findZone(*timezone)
	if err != nil {
		return Date{}, err
	}
	return newDate(t.In(loc)), nil
}

// findZone is Time.find_zone!: a Rails or IANA zone name.
func findZone(name string) (*time.Location, error) {
	if name == "UTC" || name == "Etc/UTC" {
		return time.UTC, nil
	}
	loc := api.FamilyLocation(&name)
	if loc == time.UTC {
		if _, err := time.LoadLocation(name); err != nil {
			return nil, fmt.Errorf("%w: invalid time zone %q", errInvalidDate, name)
		}
	}
	return loc, nil
}

var (
	isoDatePrefix = regexp.MustCompile(`^\s*(\d{4})-(\d{1,2})-(\d{1,2})`)
	compactDate   = regexp.MustCompile(`^\s*(\d{4})(\d{2})(\d{2})\s*$`)
)

// rubyDateParse is Date.parse for the forms banks send: ISO 8601 dates (with
// anything after the day ignored) and YYYYMMDD.
func rubyDateParse(s string) (Date, error) {
	for _, pattern := range []*regexp.Regexp{isoDatePrefix, compactDate} {
		if m := pattern.FindStringSubmatch(s); m != nil {
			t, err := time.Parse("2006-1-2", m[1]+"-"+m[2]+"-"+m[3])
			if err != nil {
				return Date{}, fmt.Errorf("%w: %q", errInvalidDate, s)
			}
			return Date{t}, nil
		}
	}
	return Date{}, fmt.Errorf("%w: %q", errInvalidDate, s)
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999Z0700",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999 -0700",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04",
}

// rubyTimeParse is Time.parse for ISO 8601 timestamps; without an offset the
// time is local, which is UTC where Rails runs.
func rubyTimeParse(s string) (time.Time, error) {
	text := strings.TrimSpace(s)
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, text); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: %q", errInvalidDate, s)
}

// parseCurrency is CurrencyNormalizable#parse_currency.
func parseCurrency(v any) *string {
	if blank(v) {
		return nil
	}
	normalized := strings.ToUpper(strings.TrimSpace(rubyToS(v)))
	if len(normalized) != 3 || strings.Trim(normalized, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return nil
	}
	if _, ok := balance.KnownCurrency(normalized); !ok {
		return nil
	}
	return &normalized
}

// bigDecimal is BigDecimal(value.to_s): nil when Ruby would raise.
func bigDecimal(v any) (decimal.Decimal, bool) {
	text := strings.TrimSpace(rubyToS(v))
	if text == "" {
		return decimal.Decimal{}, false
	}
	text = strings.ReplaceAll(text, "_", "")
	d, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, false
	}
	return d, true
}

// bigDecimalF is BigDecimal#to_s("F") (ActiveSupport's to_s): at least one
// decimal.
func bigDecimalF(d decimal.Decimal) string {
	text := d.String()
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

// signedTransactionAmount is the importer's signed_transaction_amount: DBIT
// positive, CRDT negative.
func signedTransactionAmount(tx *Object) (decimal.Decimal, bool) {
	amount, ok := bigDecimal(or(dig(tx, "transaction_amount", "amount"), tx.Get("amount")))
	if !ok {
		return decimal.Decimal{}, false
	}
	amount = amount.Abs()
	if tx.Get("credit_debit_indicator") == "CRDT" {
		amount = amount.Neg()
	}
	return amount, true
}
