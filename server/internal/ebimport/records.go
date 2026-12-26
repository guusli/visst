package ebimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// bankItem is the EnableBankingItem the sync runs for.
type bankItem struct {
	ID                          string
	FamilyID                    string
	ApplicationID               *string
	ClientCertificate           *string
	CountryCode                 *string
	SessionID                   *string
	SessionExpiresAt            *time.Time
	Status                      string
	AspspName                   *string
	AspspRequiredPSUHeaders     any
	LastPSUIP                   *string
	SyncStartDate               *Date
	FullHistoryFetchRequestedAt *time.Time
	RawPayload                  any
}

type family struct {
	ID       string
	Timezone *string
	Currency *string
}

// bankAccount is an EnableBankingAccount, with what current_account and
// account_provider give.
type bankAccount struct {
	ID                            string
	ItemID                        string
	AccountID                     *string
	UID                           *string
	Name                          *string
	Currency                      *string
	CurrentBalance                *decimal.Decimal
	PendingTotal                  *decimal.Decimal
	AnchorPendingTotal            *decimal.Decimal
	BalanceVerified               bool
	BalanceEvidenceVerified       bool
	CreditLimit                   *decimal.Decimal
	EarlyFetchedAt                *time.Time
	Ignored                       bool
	TreatBalanceAsAvailableCredit bool
	RawPayload                    any
	RawTransactionsPayload        any
	IBAN                          *string
	AccountType                   *string
	AccountStatus                 *string
	Product                       *string
	Provider                      *string
	IdentificationHashes          any
	InstitutionMetadata           any

	AccountProviderID        *string
	AccountProviderCreatedAt *time.Time
	Account                  *account
}

// account is the Sure Account a provider account is linked to.
type account struct {
	ID              string
	FamilyID        string
	Name            *string
	Status          *string
	AccountableType *string
	AccountableID   *string
	Classification  *string
	Currency        *string
	Balance         *decimal.Decimal
	CashBalance     *decimal.Decimal
}

func (a *account) accountableType() string { return deref(a.AccountableType) }

// rawTransactions is raw_transactions_payload.to_a, with each row a hash.
func (b *bankAccount) rawTransactions() []*Object {
	rows, _ := b.RawTransactionsPayload.([]any)
	out := make([]*Object, 0, len(rows))
	for _, row := range rows {
		if object, ok := row.(*Object); ok {
			out = append(out, object)
		} else {
			out = append(out, NewObject())
		}
	}
	return out
}

// apiAccountID is EnableBankingAccount#api_account_id.
func (b *bankAccount) apiAccountID() string {
	if id := deref(b.AccountID); id != "" && uuidPattern.MatchString(id) {
		return id
	}
	if uid := dig(b.RawPayload, "uid"); truthy(uid) {
		return rubyToS(uid)
	}
	if b.AccountID != nil {
		return *b.AccountID
	}
	return deref(b.UID)
}

const itemColumns = `id, family_id, application_id, client_certificate, country_code, session_id,
	session_expires_at, COALESCE(status, ''), aspsp_name, aspsp_required_psu_headers::text, last_psu_ip,
	sync_start_date, full_history_fetch_requested_at, raw_payload::text`

func (r *run) loadItem(ctx context.Context, db conn, id string) (*bankItem, error) {
	var item bankItem
	var headers, rawPayload *string
	var syncStart *time.Time
	err := db.QueryRow(ctx, `SELECT `+itemColumns+` FROM enable_banking_items WHERE id = $1`, id).Scan(
		&item.ID, &item.FamilyID, &item.ApplicationID, &item.ClientCertificate, &item.CountryCode, &item.SessionID,
		&item.SessionExpiresAt, &item.Status, &item.AspspName, &headers, &item.LastPSUIP,
		&syncStart, &item.FullHistoryFetchRequestedAt, &rawPayload)
	if err != nil {
		return nil, fmt.Errorf("load enable banking item %s: %w", id, err)
	}
	if syncStart != nil {
		item.SyncStartDate = datePtr(newDate(*syncStart))
	}
	for _, field := range []**string{&item.ClientCertificate, &item.SessionID, &item.LastPSUIP} {
		if *field, err = r.decryptText(*field); err != nil {
			return nil, err
		}
	}
	if item.AspspRequiredPSUHeaders, err = parseJSONText(headers); err != nil {
		return nil, err
	}
	if item.RawPayload, err = r.decryptJSON(rawPayload); err != nil {
		return nil, err
	}
	return &item, nil
}

const bankAccountColumns = `eba.id, eba.enable_banking_item_id, eba.account_id, eba.uid, eba.name, eba.currency,
	eba.current_balance::text, eba.pending_total::text, eba.anchor_pending_total::text, eba.balance_verified,
	eba.balance_evidence_verified, eba.credit_limit::text, eba.early_fetched_at, eba.ignored,
	eba.treat_balance_as_available_credit, eba.raw_payload::text, eba.raw_transactions_payload::text, eba.iban,
	eba.account_type, eba.account_status, eba.product, eba.provider, eba.identification_hashes::text,
	eba.institution_metadata::text,
	ap.id, ap.created_at,
	a.id, a.family_id, a.name, a.status, a.accountable_type, a.accountable_id, a.classification, a.currency,
	a.balance::text, a.cash_balance::text`

const bankAccountJoins = `
	LEFT JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
	LEFT JOIN accounts a ON a.id = ap.account_id`

// loadBankAccounts runs a query selecting bankAccountColumns.
func (r *run) loadBankAccounts(ctx context.Context, db conn, sql string, args ...any) ([]*bankAccount, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("load enable banking accounts: %w", err)
	}
	defer rows.Close()
	var out []*bankAccount
	for rows.Next() {
		b, err := r.scanBankAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load enable banking accounts: %w", err)
	}
	return out, nil
}

func (r *run) scanBankAccount(row pgx.Row) (*bankAccount, error) {
	var b bankAccount
	var balance, pendingTotal, anchorPending, creditLimit, rawPayload, rawTransactions, hashes, metadata *string
	var accountID, accountFamily, accountBalance, accountCash *string
	acc := account{}
	err := row.Scan(&b.ID, &b.ItemID, &b.AccountID, &b.UID, &b.Name, &b.Currency,
		&balance, &pendingTotal, &anchorPending, &b.BalanceVerified,
		&b.BalanceEvidenceVerified, &creditLimit, &b.EarlyFetchedAt, &b.Ignored,
		&b.TreatBalanceAsAvailableCredit, &rawPayload, &rawTransactions, &b.IBAN,
		&b.AccountType, &b.AccountStatus, &b.Product, &b.Provider, &hashes, &metadata,
		&b.AccountProviderID, &b.AccountProviderCreatedAt,
		&accountID, &accountFamily, &acc.Name, &acc.Status, &acc.AccountableType, &acc.AccountableID, &acc.Classification, &acc.Currency,
		&accountBalance, &accountCash)
	if err != nil {
		return nil, fmt.Errorf("scan enable banking account: %w", err)
	}
	for _, pair := range []struct {
		text *string
		into **decimal.Decimal
	}{{balance, &b.CurrentBalance}, {pendingTotal, &b.PendingTotal}, {anchorPending, &b.AnchorPendingTotal}, {creditLimit, &b.CreditLimit}, {accountBalance, &acc.Balance}, {accountCash, &acc.CashBalance}} {
		if *pair.into, err = decimalText(pair.text); err != nil {
			return nil, err
		}
	}
	if b.RawPayload, err = r.decryptJSON(rawPayload); err != nil {
		return nil, err
	}
	if b.RawTransactionsPayload, err = r.decryptJSON(rawTransactions); err != nil {
		return nil, err
	}
	if b.IBAN, err = r.decryptText(b.IBAN); err != nil {
		return nil, err
	}
	if b.IdentificationHashes, err = parseJSONText(hashes); err != nil {
		return nil, err
	}
	if b.InstitutionMetadata, err = parseJSONText(metadata); err != nil {
		return nil, err
	}
	if accountID != nil {
		acc.ID = *accountID
		acc.FamilyID = deref(accountFamily)
		b.Account = &acc
	}
	return &b, nil
}

func (r *run) itemAccounts(ctx context.Context, db conn, where string, args ...any) ([]*bankAccount, error) {
	sql := `SELECT ` + bankAccountColumns + ` FROM enable_banking_accounts eba` + bankAccountJoins +
		` WHERE eba.enable_banking_item_id = $1 ` + where
	return r.loadBankAccounts(ctx, db, sql, append([]any{r.item.ID}, args...)...)
}

// reloadBankAccount reads the account again (lock! when forUpdate).
func (r *run) reloadBankAccount(ctx context.Context, db conn, id string, forUpdate bool) (*bankAccount, error) {
	sql := `SELECT ` + bankAccountColumns + ` FROM enable_banking_accounts eba` + bankAccountJoins + ` WHERE eba.id = $1`
	if forUpdate {
		sql += ` FOR UPDATE OF eba`
	}
	return r.scanBankAccount(db.QueryRow(ctx, sql, id))
}

func parseJSONText(text *string) (any, error) {
	if text == nil {
		return nil, nil
	}
	value, err := parseJSON([]byte(*text))
	if err != nil {
		return nil, fmt.Errorf("json column: %w", err)
	}
	return value, nil
}

// decryptText reads a string column declared `encrypts`; an unencrypted
// value is read as it is (support_unencrypted_data).
func (r *run) decryptText(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	plain, err := r.opts.Decryptor.Decrypt(*value)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	return &plain, nil
}

// decryptJSON reads a json(b) column declared `encrypts`. Postgres keeps the
// encrypted message as a jsonb object, so it is written back out in the
// order Rails reads it ({"p":..,"h":..}) to be opened.
func (r *run) decryptJSON(text *string) (any, error) {
	if text == nil {
		return nil, nil
	}
	var envelope struct {
		P *string         `json:"p"`
		H json.RawMessage `json:"h"`
	}
	if err := json.Unmarshal([]byte(*text), &envelope); err == nil && envelope.P != nil && len(envelope.H) > 0 {
		p, err := json.Marshal(*envelope.P)
		if err != nil {
			return nil, err
		}
		plain, err := r.opts.Decryptor.Decrypt(`{"p":` + string(p) + `,"h":` + string(envelope.H) + `}`)
		if err != nil {
			return nil, fmt.Errorf("decrypt json column: %w", err)
		}
		return parseJSONText(&plain)
	}
	return parseJSONText(text)
}

// encryptJSON is what a jsonb column declared `encrypts` stores for value:
// ActiveSupport's JSON, encrypted, or NULL for nil.
func (r *run) encryptJSON(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	encrypted, err := r.opts.Decryptor.Encrypt(encodeJSON(value, false), false)
	if err != nil {
		return nil, fmt.Errorf("encrypt json column: %w", err)
	}
	return encrypted, nil
}

func (r *run) encryptText(value *string, deterministic bool) (any, error) {
	if value == nil {
		return nil, nil
	}
	encrypted, err := r.opts.Decryptor.Encrypt(*value, deterministic)
	if err != nil {
		return nil, fmt.Errorf("encrypt: %w", err)
	}
	return encrypted, nil
}

// jsonArg is a plain json(b) column's value: ActiveSupport's JSON.
func jsonArg(value any) any {
	if value == nil {
		return nil
	}
	return encodeJSON(value, false)
}

var errNoRows = pgx.ErrNoRows

func isNoRows(err error) bool { return errors.Is(err, errNoRows) }
