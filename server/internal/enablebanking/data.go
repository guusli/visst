package enablebanking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// The data endpoints answer with the raw JSON text, so the caller can read
// it with the key order Rails keeps (it stores these payloads as they came).

// PSUHeader is one header of build_psu_headers, sent as it is named.
type PSUHeader = [2]string

// Session is get_session: GET /sessions/{id}, the id as it is.
func (p *Provider) Session(ctx context.Context, sessionID string) (string, error) {
	return p.fetch(ctx, "/sessions/"+sessionID, "", nil)
}

// CreateSession exchanges the code of a finished authorization for a
// session, with its accounts.
func (p *Provider) CreateSession(ctx context.Context, code string) (string, error) {
	body, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		return "", fmt.Errorf("encode code: %w", err)
	}
	response, answer, err := p.send(ctx, http.MethodPost, "/sessions", "", body, nil)
	if err != nil {
		return "", err
	}
	return answerText("/sessions", response, answer)
}

// AccountDetails is get_account_details: GET /accounts/{id}/details.
func (p *Provider) AccountDetails(ctx context.Context, accountID string, psu []PSUHeader) (string, error) {
	return p.fetch(ctx, "/accounts/"+cgiEscape(accountID)+"/details", "", psu)
}

// AccountBalances is get_account_balances: GET /accounts/{id}/balances.
func (p *Provider) AccountBalances(ctx context.Context, accountID string, psu []PSUHeader) (string, error) {
	return p.fetch(ctx, "/accounts/"+cgiEscape(accountID)+"/balances", "", psu)
}

// TransactionsQuery is what get_account_transactions takes.
type TransactionsQuery struct {
	DateFrom          *time.Time
	DateTo            *time.Time
	ContinuationKey   *string
	TransactionStatus string
	Strategy          string
	PSU               []PSUHeader
	// Today is Date.current, from which the WRONG_TRANSACTIONS_PERIOD
	// fallback windows are counted.
	Today time.Time
}

// fallbackDateFromDays is FALLBACK_TRANSACTIONS_DATE_FROM_DAYS.
var fallbackDateFromDays = []int{89, 60, 30}

// FallbackDateFromDays is FALLBACK_TRANSACTIONS_DATE_FROM_DAYS.
func FallbackDateFromDays() []int { return append([]int(nil), fallbackDateFromDays...) }

// AccountTransactions is get_account_transactions: GET
// /accounts/{id}/transactions, retried with a later date_from while the ASPSP
// answers WRONG_TRANSACTIONS_PERIOD.
func (p *Provider) AccountTransactions(ctx context.Context, accountID string, q TransactionsQuery) (string, error) {
	for attempt := 0; ; attempt++ {
		body, err := p.fetch(ctx, "/accounts/"+cgiEscape(accountID)+"/transactions", transactionsQuery(q), q.PSU)
		var ebErr *Error
		if err == nil || !errors.As(err, &ebErr) {
			return body, err
		}
		next, ok := nextTransactionsDateFrom(ebErr, q.DateFrom, attempt, q.Today)
		if !ok {
			return body, err
		}
		q.DateFrom = &next
	}
}

// transactionsQuery is the query hash in Rails' order, encoded as HTTParty
// encodes it (ERB::Util.url_encode).
func transactionsQuery(q TransactionsQuery) string {
	var parts []string
	if strings.TrimSpace(q.TransactionStatus) != "" {
		parts = append(parts, "transaction_status="+urlEncode(q.TransactionStatus))
	}
	if q.DateFrom != nil {
		parts = append(parts, "date_from="+q.DateFrom.Format(time.DateOnly))
	}
	if q.DateTo != nil {
		parts = append(parts, "date_to="+q.DateTo.Format(time.DateOnly))
	}
	if q.ContinuationKey != nil {
		parts = append(parts, "continuation_key="+urlEncode(*q.ContinuationKey))
	}
	if strings.TrimSpace(q.Strategy) != "" {
		parts = append(parts, "strategy="+urlEncode(q.Strategy))
	}
	return strings.Join(parts, "&")
}

// nextTransactionsDateFrom is next_transactions_date_from.
func nextTransactionsDateFrom(err *Error, current *time.Time, attempt int, today time.Time) (time.Time, bool) {
	if !err.WrongTransactionsPeriod() || attempt > len(fallbackDateFromDays) {
		return time.Time{}, false
	}
	if attempt == 0 {
		if corrected, ok := err.correctedDateFrom(); ok && (current == nil || corrected.After(*current)) {
			return corrected, true
		}
	}
	for _, days := range fallbackDateFromDays {
		candidate := today.AddDate(0, 0, -days)
		if current == nil || candidate.After(*current) {
			return candidate, true
		}
	}
	return time.Time{}, false
}

// WrongTransactionsPeriod is EnableBankingError#wrong_transactions_period?.
func (e *Error) WrongTransactionsPeriod() bool {
	data, ok := e.ResponseData.(map[string]any)
	if !ok {
		return false
	}
	return data["error"] == "WRONG_TRANSACTIONS_PERIOD" || data["code"] == "PERIOD_INVALID"
}

// correctedDateFrom is corrected_date_from. An unparseable date raises in
// Rails (Date::Error), which ends the fetch; here it is no correction.
func (e *Error) correctedDateFrom() (time.Time, bool) {
	data, ok := e.ResponseData.(map[string]any)
	if !ok {
		return time.Time{}, false
	}
	detail, ok := data["detail"].(map[string]any)
	if !ok {
		return time.Time{}, false
	}
	value, ok := detail["date_from"].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// fetch is a GET answered as handle_response does, with the JSON text of a
// successful answer ("{}" for an empty one).
func (p *Provider) fetch(ctx context.Context, path, rawQuery string, headers []PSUHeader) (string, error) {
	response, body, err := p.send(ctx, http.MethodGet, path, rawQuery, nil, safePSUHeaders(headers))
	if err != nil {
		return "", err
	}
	return answerText(path, response, body)
}

func answerText(path string, response *http.Response, body string) (string, error) {
	switch response.StatusCode {
	case 200, 201:
		if strings.TrimSpace(body) == "" {
			return "{}", nil
		}
		if _, err := decodeJSON(body); err != nil {
			return "", errResponseNotJSON
		}
		return body, nil
	case 204:
		return "{}", nil
	}
	_, err := handleResponse(response, body)
	if err == nil {
		return "", fmt.Errorf("enable banking %s: status %d not handled", path, response.StatusCode)
	}
	return "", err
}

// safePSUHeaders is safe_psu_headers: the PSU headers never replace the
// auth headers.
func safePSUHeaders(headers []PSUHeader) [][2]string {
	var kept [][2]string
	for _, header := range headers {
		switch header[0] {
		case "Authorization", "Accept", "Content-Type":
			continue
		}
		kept = append(kept, header)
	}
	return kept
}

// cgiEscape is CGI.escape.
func cgiEscape(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c == ' ':
			b.WriteByte('+')
		case isUnreserved(c):
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// urlEncode is ERB::Util.url_encode.
func urlEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if isUnreserved(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func isUnreserved(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~'
}
