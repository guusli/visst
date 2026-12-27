package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgAlreadySetUp = "One of these accounts is already linked. Reload and try again."
	msgNotLinkable  = "%s can't be linked. It must be an account of yours without a bank link, for money or a credit card."
	msgNotLinked    = "This account isn't linked to a bank."
)

// bankChoiceTypes is BankConnectionsController::ACCOUNT_TYPES.
var bankChoiceTypes = map[string]string{"depository": "Depository", "credit_card": "CreditCard", "loan": "Loan"}

// Provider::EnableBankingAdapter.supported_account_types
var linkableAccountTypes = []string{"Depository", "CreditCard"}

type bankChoice map[string]any

func (c bankChoice) action() any { return c["action"] }

// requestedBankChoices is BankConnectionsController#requested_choices.
func requestedBankChoices(params writeParams) ([]bankChoice, error) {
	list, ok := params["accounts"].([]any)
	if !ok || len(list) == 0 {
		return nil, invalidParam("accounts")
	}
	choices := make([]bankChoice, 0, len(list))
	ids := map[string]bool{}
	for _, item := range list {
		choice, ok := item.(map[string]any)
		if !ok {
			return nil, invalidParam("accounts")
		}
		ids[rubyValueKey(choice["id"])] = true
		choices = append(choices, choice)
	}
	if len(ids) != len(choices) {
		return nil, invalidParam("accounts")
	}
	for _, choice := range choices {
		if !validBankChoice(choice) {
			return nil, invalidParam("accounts")
		}
	}
	return choices, nil
}

func validBankChoice(choice bankChoice) bool {
	typeName, _ := choice["type"].(string)
	accountable, known := bankChoiceTypes[typeName]
	switch choice.action() {
	case "create":
		if !known {
			return false
		}
		subtype, isString := choice["subtype"].(string)
		return choice["subtype"] == nil || (isString && containsString(accountableSubtypeOrder[accountable], subtype))
	case "link":
		_, isString := choice["account_id"].(string)
		return isString
	case "ignore":
		return true
	}
	return false
}

// rubyValueKey tells JSON values apart as Array#uniq does (eql?): 1 and 1.0
// differ, 1.0 and 1.00 do not.
func rubyValueKey(value any) string {
	if number, ok := value.(json.Number); ok {
		return "number:" + rubyNumberToS(number.String())
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%T:%v", value, value)
	}
	return fmt.Sprintf("%T:%s", value, encoded)
}

// errSetUpRefused rolls set_up_accounts back with its error message.
type errSetUpRefused struct{ message string }

func (e errSetUpRefused) Error() string { return e.message }

// setUpBankAccounts is BankConnectionsController#set_up_accounts: all or
// nothing, each bank account becomes a new account, is linked to one, or is
// ignored; then the connection syncs if anything was linked.
func (s *Server) setUpBankAccounts(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if !requireAdmin(w, r) {
		return
	}
	choices, err := requestedBankChoices(req.params)
	if s.writeFailed(w, r, err) {
		return
	}
	linked := false
	for _, choice := range choices {
		linked = linked || choice.action() != "ignore"
	}
	ctx := r.Context()
	var id string
	err = s.inTx(ctx, func(q *store.Queries) error {
		var err error
		id, err = s.setUpBankAccountsIn(ctx, q, req, r.PathValue("id"), choices)
		return err
	})
	var refused errSetUpRefused
	if errors.As(err, &refused) {
		writeError(w, http.StatusUnprocessableEntity, refused.message)
		return
	}
	if s.writeFailed(w, r, err) {
		return
	}
	if linked {
		target := syncable{Type: "EnableBankingItem", ID: id, FamilyID: req.current.Family.ID}
		if err := s.syncTargetLater(ctx, req.current, target); err != nil {
			internalError(w, r, err)
			return
		}
	}
	s.renderBankConnection(w, r, req.current, id, http.StatusOK)
}

func (s *Server) setUpBankAccountsIn(ctx context.Context, q *store.Queries, req *writeRequest, id string, choices []bankChoice) (string, error) {
	connection, err := s.bankConnectionByID(ctx, q, req.current, id)
	if err != nil {
		return "", err
	}
	now := railsNow()
	if req.params.has("sync_start_date") {
		date, err := req.params.date("sync_start_date")
		if err != nil {
			return "", err
		}
		changed := connection
		changed.SyncStartDate = optionalPgDate(date)
		if err := saveBankConnection(ctx, q, connection, changed, now); err != nil {
			return "", err
		}
		connection = changed
	}
	setUp := bankAccountSetUp{s: s, q: q, current: req.current, connection: connection, now: now}
	for _, choice := range choices {
		if err := setUp.apply(ctx, choice); err != nil {
			return "", err
		}
	}
	done := connection
	done.PendingAccountSetup = ptr(false)
	return connection.ID, saveBankConnection(ctx, q, connection, done, now)
}

// bankAccountSetUp is BankConnectionsController#set_up for each choice.
type bankAccountSetUp struct {
	s          *Server
	q          *store.Queries
	current    *Current
	connection bankConnection
	now        time.Time
}

func (b bankAccountSetUp) apply(ctx context.Context, choice bankChoice) error {
	id, ok := paramUUID(choice["id"])
	if !ok {
		return errRecordNotFound
	}
	bankAccount, err := b.q.LockBankAccount(ctx, store.LockBankAccountParams{ID: id, ItemID: b.connection.ID})
	if err != nil {
		return notFoundAs(err, "lock bank account")
	}
	if bankAccount.Linked {
		return errSetUpRefused{msgAlreadySetUp}
	}
	var accountID string
	switch choice.action() {
	case "ignore":
		return b.ignore(ctx, bankAccount)
	case "create":
		accountID, err = b.createAccount(ctx, bankAccount, choice)
	case "link":
		accountID, err = b.linkableAccount(ctx, choice["account_id"].(string))
	}
	if err != nil {
		return err
	}
	return b.link(ctx, accountID, bankAccount)
}

// ignore is IgnorableProviderAccount#ignore!.
func (b bankAccountSetUp) ignore(ctx context.Context, bankAccount store.LockBankAccountRow) error {
	if err := b.validateBankAccount(ctx, bankAccount); err != nil {
		return err
	}
	if bankAccount.Ignored && !bankAccount.CurrentBalance.Valid && !bankAccount.HasRawPayload && !bankAccount.HasRawTransactionsPayload {
		return nil
	}
	if err := b.q.IgnoreBankAccount(ctx, store.IgnoreBankAccountParams{ID: bankAccount.ID, Now: pgTimestamp(b.now)}); err != nil {
		return fmt.Errorf("ignore bank account: %w", err)
	}
	return nil
}

// validateBankAccount runs EnableBankingAccount's validations.
func (b bankAccountSetUp) validateBankAccount(ctx context.Context, bankAccount store.LockBankAccountRow) error {
	messages := []string{}
	if !present(bankAccount.Name) {
		messages = append(messages, "Name can't be blank")
	}
	if !present(bankAccount.Currency) {
		messages = append(messages, "Currency can't be blank")
	}
	if !present(bankAccount.Uid) {
		messages = append(messages, "Uid can't be blank")
	}
	if bankAccount.Uid != nil {
		taken, err := b.q.BankAccountUIDTaken(ctx, store.BankAccountUIDTakenParams{Uid: bankAccount.Uid, ItemID: b.connection.ID, ID: bankAccount.ID})
		if err != nil {
			return fmt.Errorf("check bank account uid: %w", err)
		}
		if taken {
			messages = append(messages, "Uid has already been taken")
		}
	}
	if len(messages) > 0 {
		return recordInvalid(messages)
	}
	return nil
}

// link is AccountProvider.create!, whose after_create stops ignoring the
// bank account.
func (b bankAccountSetUp) link(ctx context.Context, accountID string, bankAccount store.LockBankAccountRow) error {
	err := b.q.InsertAccountProvider(ctx, store.InsertAccountProviderParams{AccountID: accountID, ProviderID: bankAccount.ID, Now: pgTimestamp(b.now)})
	if err != nil {
		return fmt.Errorf("link account: %w", err)
	}
	if !bankAccount.Ignored {
		return nil
	}
	if err := b.validateBankAccount(ctx, bankAccount); err != nil {
		return err
	}
	if err := b.q.StopIgnoringBankAccount(ctx, store.StopIgnoringBankAccountParams{ID: bankAccount.ID, Now: pgTimestamp(b.now)}); err != nil {
		return fmt.Errorf("stop ignoring bank account: %w", err)
	}
	return nil
}

// linkableAccount is the account a link choice names, refused unless it is
// the user's to edit, a money or credit card account, not linked and not
// being deleted.
func (b bankAccountSetUp) linkableAccount(ctx context.Context, id string) (string, error) {
	uuid, ok := railsUUID(id)
	if !ok {
		return "", errRecordNotFound
	}
	account, err := b.q.GetLinkableAccount(ctx, store.GetLinkableAccountParams{AccountID: uuid, FamilyID: b.current.Family.ID, UserID: b.current.User.ID})
	if err != nil {
		return "", notFoundAs(err, "load account to link")
	}
	linkable := containsString(linkableAccountTypes, deref(account.AccountableType)) && !account.Linked &&
		deref(account.Status) != "pending_deletion" && mayEditAccount(account.OwnerID, account.SharePermission, b.current)
	if !linkable {
		return "", errSetUpRefused{fmt.Sprintf(msgNotLinkable, deref(account.Name))}
	}
	return account.ID, nil
}

// createAccount is Account.create_from_enable_banking_account and
// Account.create_and_sync without the initial sync: the account and its
// accountable, the opening balance two years back, shares when the family
// shares by default.
func (b bankAccountSetUp) createAccount(ctx context.Context, bankAccount store.LockBankAccountRow, choice bankChoice) (string, error) {
	accountableType := bankChoiceTypes[choice["type"].(string)]
	subtype, _ := choice["subtype"].(string)
	if subtype == "" && accountableType == "CreditCard" && choice["subtype"] == nil {
		subtype = "credit_card"
	}
	balance, err := openingBankBalance(bankAccount.CurrentBalance, accountableType)
	if err != nil {
		return "", err
	}
	currency := "EUR"
	if bankAccount.Currency != nil {
		currency = *bankAccount.Currency
	}
	messages := []string{}
	if !present(bankAccount.Name) {
		messages = append(messages, "Name can't be blank")
	}
	if rubyBlank(currency) {
		messages = append(messages, "Currency can't be blank")
	}
	if _, err := b.q.LockUserFamily(ctx, b.current.User.ID); err != nil {
		return "", fmt.Errorf("lock owner: %w", err)
	}
	if len(messages) > 0 {
		return "", recordInvalid(messages)
	}
	accountableID, err := b.insertAccountable(ctx, accountableType, subtype)
	if err != nil {
		return "", err
	}
	id, err := b.q.InsertBankLinkedAccount(ctx, store.InsertBankLinkedAccountParams{
		FamilyID: b.current.Family.ID, OwnerID: &b.current.User.ID, Name: bankAccount.Name, Balance: pgNumeric(balance),
		Currency: &currency, AccountableType: &accountableType, AccountableID: &accountableID, Now: pgTimestamp(b.now),
	})
	if err != nil {
		return "", fmt.Errorf("create account: %w", err)
	}
	account := valuationAccount{ID: id, AccountableType: accountableType, Currency: currency}
	if _, err := createValuationEntry(ctx, b.q, account, "opening_anchor", balance, yearsAgo(today(b.current.Location), 2), b.current, b.now); err != nil {
		return "", err
	}
	return id, b.shareByDefault(ctx, id)
}

func (b bankAccountSetUp) insertAccountable(ctx context.Context, accountableType, subtype string) (string, error) {
	var stored *string
	if subtype != "" {
		stored = &subtype
	}
	var id string
	var err error
	switch accountableType {
	case "Depository":
		id, err = b.q.InsertDepositoryAccountable(ctx, store.InsertDepositoryAccountableParams{Subtype: stored, Now: pgTimestamp(b.now)})
	case "CreditCard":
		id, err = b.q.InsertCreditCardAccountable(ctx, store.InsertCreditCardAccountableParams{Subtype: stored, Now: pgTimestamp(b.now)})
	case "Loan":
		id, err = b.q.InsertLoanAccountable(ctx, store.InsertLoanAccountableParams{Subtype: stored, Now: pgTimestamp(b.now)})
	}
	if err != nil {
		return "", fmt.Errorf("create %s: %w", accountableType, err)
	}
	return id, nil
}

func (b bankAccountSetUp) shareByDefault(ctx context.Context, accountID string) error {
	shared, err := b.q.FamilySharesByDefault(ctx, b.current.Family.ID)
	if err != nil {
		return fmt.Errorf("family sharing: %w", err)
	}
	if !shared {
		return nil
	}
	err = b.q.AutoShareAccount(ctx, store.AutoShareAccountParams{AccountID: accountID, FamilyID: b.current.Family.ID, OwnerID: b.current.User.ID, Now: pgTimestamp(b.now)})
	if err != nil {
		return fmt.Errorf("share account: %w", err)
	}
	return nil
}

// openingBankBalance is current_balance || 0, positive for liabilities.
func openingBankBalance(value pgtype.Numeric, accountableType string) (decimal.Decimal, error) {
	balance, err := numericDecimal(value)
	if err != nil {
		return decimal.Decimal{}, err
	}
	if balance == nil {
		return decimal.Zero, nil
	}
	if accountableType == "CreditCard" || accountableType == "Loan" {
		return balance.Abs(), nil
	}
	return *balance, nil
}

func pgNumeric(value decimal.Decimal) pgtype.Numeric {
	var numeric pgtype.Numeric
	if err := numeric.Scan(value.String()); err != nil {
		return pgtype.Numeric{}
	}
	return numeric
}

// yearsAgo is n.years.ago.to_date: the same day n years back, or the last
// day of that month.
func yearsAgo(day Date, n int) Date {
	year, month := day.Year()-n, day.Month()
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return newDate(year, month, min(day.Day(), last))
}

// unlinkAccount is AccountsController#unlink: the account keeps its data,
// the bank account stays on its connection.
func (s *Server) unlinkAccount(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	row, ok := s.writableAccountRow(w, r, req)
	if !ok {
		return
	}
	if !mayEditAccount(row.OwnerID, row.SharePermission, req.current) {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	if !row.Linked {
		writeError(w, http.StatusUnprocessableEntity, msgNotLinked)
		return
	}
	if err := s.queries.DeleteAccountLinks(r.Context(), row.ID); err != nil {
		internalError(w, r, fmt.Errorf("unlink account: %w", err))
		return
	}
	s.writeAccountDetails(w, r, req.current, row.ID)
}
