package ebimport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/enablebanking"
)

const (
	importerSource = "EnableBankingItem::Importer"

	maxPaginationPages        = 100
	maxLongestPaginationPages = 1000
	storedRowLookbackDays     = 89
	fullHistoryRequestWindow  = time.Hour
	unlinkedRetentionDays     = 7

	msgSessionInvalid      = "Session expired. Please reconnect your bank."
	msgNetworkUnreachable  = "The banking service is temporarily unreachable. Please try again later."
	msgAPIError            = "A communication error occurred with the bank."
	msgUnexpected          = "An unexpected error occurred during synchronization."
	pendingUnsupportedText = "ASPSP does not support the PDNG transaction status; skipping pending transactions and continuing with booked transactions only"
)

// importer is EnableBankingItem::Importer: its state lives for one sync.
type importer struct {
	r *run

	syncError              *string
	sessionError           *string
	earlyFetchTruncated    int
	fullHistoryRequestedAt *time.Time
	fullHistoryIncomplete  bool
	// pendingRows is pending_rows_by_account: a key is present once the
	// account's transaction fetch succeeded.
	pendingRows          map[string][]*Object
	pendingSetIncomplete map[string]bool
}

// importResult is the hash Importer#import returns.
type importResult struct {
	Success               bool
	Error                 string
	AccountsUpdated       int
	AccountsFailed        int
	TransactionsImported  int
	TransactionsFailed    int
	BalancesFailed        int
	TransactionsTruncated int
}

func newImporter(r *run) *importer {
	return &importer{r: r, pendingRows: map[string][]*Object{}, pendingSetIncomplete: map[string]bool{}}
}

// fetchResult is fetch_and_store_transactions' hash.
type fetchResult struct {
	Success   bool
	Count     int
	Truncated bool
	Error     string
	Exception error
}

// importData is Importer#import.
func (i *importer) importData(ctx context.Context) (importResult, error) {
	r := i.r
	if !r.sessionValid() {
		if err := r.setItemStatus(ctx, "requires_update"); err != nil {
			return importResult{}, err
		}
		return importResult{Error: msgSessionInvalid}, nil
	}
	session, err := i.fetchSessionData(ctx)
	if err != nil {
		return importResult{}, err
	}
	if session == nil {
		message := msgUnexpected
		if i.sessionError != nil {
			message = *i.sessionError
		}
		return importResult{Error: message}, nil
	}
	if err := i.storeItemSnapshot(ctx, session); err != nil {
		if ctx.Err() != nil {
			return importResult{}, err
		}
		r.log.Error("EnableBankingItem::Importer - Failed to store session snapshot", "error", err)
	}
	accountsData, _ := session.Get("accounts").([]any)
	if err := i.syncUIDsFromAccountsData(ctx, accountsData); err != nil {
		return importResult{}, err
	}
	i.earlyFetchTruncated = 0
	if err := i.handleFullHistoryRequest(ctx); err != nil {
		return importResult{}, err
	}

	result := importResult{}
	if present(session.Get("accounts")) {
		if err := i.updateLinkedAccounts(ctx, accountsData, &result); err != nil {
			return importResult{}, err
		}
	}
	linked, err := r.itemAccounts(ctx, r.pool, `AND ap.id IS NOT NULL AND a.id IS NOT NULL AND a.status IN ('draft', 'active')`)
	if err != nil {
		return importResult{}, err
	}
	for _, b := range linked {
		if ctx.Err() != nil {
			return importResult{}, ctx.Err()
		}
		fetched := i.fetchAndStoreTransactions(ctx, b)
		if fetched.Success {
			result.TransactionsImported += fetched.Count
			if fetched.Truncated {
				result.TransactionsTruncated++
			}
		} else {
			result.TransactionsFailed++
			i.promote(fetched.Error)
		}
		if !i.fetchAndUpdateBalance(ctx, b) {
			result.BalancesFailed++
		}
	}
	newer, err := i.newerFullHistoryRequest(ctx)
	if err != nil {
		return importResult{}, err
	}
	if newer {
		if err := i.handleFullHistoryRequest(ctx); err != nil {
			return importResult{}, err
		}
	}
	result.Success = result.AccountsFailed == 0 && result.TransactionsFailed == 0
	result.TransactionsTruncated += i.earlyFetchTruncated
	if !result.Success {
		result.Error = msgUnexpected
		if i.syncError != nil {
			result.Error = *i.syncError
		}
	}
	return result, nil
}

// updateLinkedAccounts is the loop over session_data[:accounts]: only a
// hash for a linked uid updates the provider account.
func (i *importer) updateLinkedAccounts(ctx context.Context, accountsData []any, result *importResult) error {
	r := i.r
	rows, err := r.pool.Query(ctx, `SELECT eba.uid FROM enable_banking_accounts eba
		INNER JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
		WHERE eba.enable_banking_item_id = $1`, r.item.ID)
	if err != nil {
		return fmt.Errorf("linked uids: %w", err)
	}
	uids, err := pgx.CollectRows(rows, pgx.RowTo[*string])
	if err != nil {
		return fmt.Errorf("linked uids: %w", err)
	}
	existing := map[string]bool{}
	for _, uid := range uids {
		existing[deref(uid)] = true
	}
	for _, data := range accountsData {
		var uid string
		switch v := data.(type) {
		case string:
			uid = v
		case *Object:
			uid = rubyToS(or(v.Get("identification_hash"), v.Get("uid")))
		}
		if !present(uid) || !existing[uid] {
			continue
		}
		object, ok := data.(*Object)
		if !ok {
			continue
		}
		if err := i.importAccount(ctx, object); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			result.AccountsFailed++
			i.promote(i.handleSyncError(ctx, err, false))
			r.log.Error("EnableBankingItem::Importer - Failed to update account", "uid", uid, "error", err)
			continue
		}
		result.AccountsUpdated++
	}
	return nil
}

func (i *importer) promote(message string) {
	if i.syncError == nil || message == msgSessionInvalid {
		i.syncError = &message
	}
}

// handleSyncError is handle_sync_error: the message for the sync's error.
func (i *importer) handleSyncError(ctx context.Context, err error, sessionLevel bool) string {
	var providerErr *enablebanking.Error
	isProvider := errors.As(err, &providerErr)
	if sessionLevel && isProvider && (providerErr.Type == "unauthorized" || providerErr.Type == "not_found") {
		if updateErr := i.r.setItemStatus(ctx, "requires_update"); updateErr != nil {
			i.r.log.Error("EnableBankingItem::Importer - status update failed", "error", updateErr)
		}
		return msgSessionInvalid
	}
	switch {
	case networkError(err):
		return msgNetworkUnreachable
	case isProvider:
		return msgAPIError
	default:
		return msgUnexpected
	}
}

// networkError is NETWORK_ERRORS or a request_failed/timeout provider error.
func networkError(err error) bool {
	var providerErr *enablebanking.Error
	if errors.As(err, &providerErr) {
		return providerErr.Type == "request_failed" || providerErr.Type == "timeout"
	}
	var netErr net.Error
	var opErr *net.OpError
	return errors.As(err, &netErr) || errors.As(err, &opErr) || errors.Is(err, syscall.ECONNREFUSED)
}

// fetchSessionData is fetch_session_data; nil (and sessionError) when the
// fetch failed.
func (i *importer) fetchSessionData(ctx context.Context) (*Object, error) {
	r := i.r
	text, err := r.provider.Session(ctx, deref(r.item.SessionID))
	if err == nil {
		var parsed any
		if parsed, err = parseJSON([]byte(text)); err == nil {
			session, ok := parsed.(*Object)
			if !ok {
				session = NewObject()
			}
			i.reconcileSessionExpiry(ctx, session)
			return session, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	r.log.Error("EnableBankingItem::Importer - Enable Banking API error", "error", err)
	message := i.handleSyncError(ctx, err, true)
	i.sessionError = &message
	return nil, nil
}

// reconcileSessionExpiry is EnableBankingItem#reconcile_session_expiry!.
func (i *importer) reconcileSessionExpiry(ctx context.Context, session *Object) {
	r := i.r
	validUntil := dig(session, "access", "valid_until")
	if blank(validUntil) {
		return
	}
	parsed, err := zoneParse(rubyToS(validUntil), r.loc)
	if err != nil {
		r.log.Warn("EnableBankingItem - Failed to reconcile session expiry", "error", err)
		return
	}
	parsed = railsTime(parsed)
	if r.item.SessionExpiresAt != nil && r.item.SessionExpiresAt.Equal(parsed) {
		return
	}
	c := changes{}
	c.set("session_expires_at", parsed)
	if err := c.update(ctx, r.pool, "enable_banking_items", r.item.ID, r.now()); err != nil {
		r.log.Warn("EnableBankingItem - Failed to reconcile session expiry", "error", err)
		return
	}
	r.item.SessionExpiresAt = &parsed
}

// zoneParse is Time.zone.parse for the timestamps Enable Banking sends.
func zoneParse(s string, loc *time.Location) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999Z0700", "2006-01-02 15:04:05.999999999Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999", time.DateOnly} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%w: %q", errInvalidDate, s)
}

// symbolKeyedChange is whether assigning a hash parsed with
// symbolize_names (as the provider returns) changes a jsonb attribute read
// back with string keys: Ruby's == tells them apart unless both are empty.
func symbolKeyedChange(stored any, assigned *Object) bool {
	if assigned.Len() > 0 {
		return true
	}
	storedObject, ok := stored.(*Object)
	return !ok || storedObject.Len() > 0
}

// storeItemSnapshot is EnableBankingItem#upsert_enable_banking_snapshot!.
func (i *importer) storeItemSnapshot(ctx context.Context, session *Object) error {
	r := i.r
	if !symbolKeyedChange(r.item.RawPayload, session) {
		return nil
	}
	encrypted, err := r.encryptJSON(session)
	if err != nil {
		return err
	}
	c := changes{}
	c.set("raw_payload", encrypted)
	if err := c.update(ctx, r.pool, "enable_banking_items", r.item.ID, r.now()); err != nil {
		return err
	}
	r.item.RawPayload = session
	return nil
}

// findAccountByHash is find_enable_banking_account_by_hash.
func (i *importer) findAccountByHash(ctx context.Context, db conn, hash any) (*bankAccount, error) {
	if blank(hash) {
		return nil, nil
	}
	value := rubyToS(hash)
	accounts, err := i.r.itemAccounts(ctx, db, `AND eba.uid = $2 LIMIT 1`, value)
	if err != nil {
		return nil, err
	}
	if len(accounts) > 0 {
		return accounts[0], nil
	}
	accounts, err = i.r.itemAccounts(ctx, db, `AND eba.identification_hashes @> $2::jsonb LIMIT 1`, encodeJSON([]any{value}, false))
	if err != nil || len(accounts) == 0 {
		return nil, err
	}
	return accounts[0], nil
}

// syncUIDsFromAccountsData is sync_uids_from_accounts_data.
func (i *importer) syncUIDsFromAccountsData(ctx context.Context, accountsData []any) error {
	for _, data := range accountsData {
		object, ok := data.(*Object)
		if !ok {
			continue
		}
		hash, uid := object.Get("identification_hash"), object.Get("uid")
		if blank(hash) || blank(uid) {
			continue
		}
		b, err := i.findAccountByHash(ctx, i.r.pool, hash)
		if err != nil {
			return err
		}
		current := rubyToS(uid)
		if b == nil || deref(b.AccountID) == current {
			continue
		}
		c := changes{}
		c.set("account_id", current)
		if err := c.update(ctx, i.r.pool, "enable_banking_accounts", b.ID, i.r.now()); err != nil {
			return err
		}
	}
	return nil
}

// importAccount is import_account: the session's account hash written to
// the provider account (upsert_enable_banking_snapshot!, then save!).
func (i *importer) importAccount(ctx context.Context, data *Object) error {
	b, err := i.findAccountByHash(ctx, i.r.pool, or(data.Get("identification_hash"), data.Get("uid")))
	if err != nil || b == nil {
		return err
	}
	return inTx(ctx, i.r.pool, func(tx pgx.Tx) error {
		locked, err := i.r.reloadBankAccount(ctx, tx, b.ID, true)
		if err != nil {
			return err
		}
		if locked.Ignored {
			return nil
		}
		return i.writeAccountSnapshot(ctx, tx, locked, data)
	})
}

// writeAccountSnapshot is EnableBankingAccount#upsert_enable_banking_snapshot!'s update!.
func (i *importer) writeAccountSnapshot(ctx context.Context, db conn, b *bankAccount, snapshot *Object) error {
	r := i.r
	accountIDData := NewObject()
	switch raw := snapshot.Get("account_id").(type) {
	case *Object:
		accountIDData = raw
	case []any:
		if len(raw) > 0 {
			if _, ok := raw[0].(*Object); ok {
				for _, item := range raw {
					if object, ok := item.(*Object); ok && present(object.Get("iban")) {
						accountIDData = object
						break
					}
				}
			}
		}
	}
	iban := or(accountIDData.Get("iban"), snapshot.Get("iban"))
	currency := parseCurrency(snapshot.Get("currency"))
	if currency == nil {
		currency = parseCurrency(deref(b.Currency))
	}
	if currency == nil {
		currency = ptr("EUR")
	}
	name := accountSnapshotName(snapshot.Get("name"), iban)
	creditLimit := dig(snapshot, "credit_limit", "amount")
	var limit *string
	if !blank(creditLimit) {
		if d, ok := bigDecimal(creditLimit); ok {
			limit = ptr(roundScale(d, 4).String())
		}
	}
	hashes := snapshot.Get("identification_hashes")
	if !truthy(hashes) {
		hashes = []any{}
	}
	metadata := NewObject()
	for _, pair := range [][2]any{
		{"name", stringOrNil(r.item.AspspName)}, {"aspsp_name", stringOrNil(r.item.AspspName)},
		{"bic", dig(snapshot, "account_servicer", "bic_fi")}, {"servicer_name", dig(snapshot, "account_servicer", "name")},
	} {
		if pair[1] != nil {
			metadata.Set(pair[0].(string), pair[1])
		}
	}

	c := changes{}
	if b.CurrentBalance != nil {
		c.set("current_balance", nil)
	}
	stringColumn := func(column string, stored *string, value any) {
		var next *string
		if value != nil {
			next = ptr(rubyToS(value))
		}
		if !equalPtr(stored, next) {
			c.set(column, next)
		}
	}
	stringColumn("currency", b.Currency, *currency)
	stringColumn("name", b.Name, name)
	stringColumn("account_id", b.AccountID, snapshot.Get("uid"))
	uid := or(snapshot.Get("identification_hash"), snapshot.Get("uid"))
	stringColumn("uid", b.UID, uid)
	if iban != nil && !equalPtr(b.IBAN, ptr(rubyToS(iban))) || iban == nil && b.IBAN != nil {
		var value *string
		if iban != nil {
			value = ptr(rubyToS(iban))
		}
		encrypted, err := r.encryptText(value, false)
		if err != nil {
			return err
		}
		c.set("iban", encrypted)
	}
	stringColumn("account_type", b.AccountType, or(snapshot.Get("cash_account_type"), snapshot.Get("account_type")))
	stringColumn("account_status", b.AccountStatus, "active")
	stringColumn("provider", b.Provider, "enable_banking")
	stringColumn("product", b.Product, snapshot.Get("product"))
	var storedLimit *string
	if b.CreditLimit != nil {
		storedLimit = ptr(b.CreditLimit.String())
	}
	if limit == nil && storedLimit != nil || limit != nil && (b.CreditLimit == nil || !b.CreditLimit.Equal(mustDecimal(*limit))) {
		c.set("credit_limit", limit)
	}
	if !rubyEqual(b.IdentificationHashes, hashes) {
		c.set("identification_hashes", jsonArg(hashes))
	}
	if symbolKeyedChange(b.InstitutionMetadata, metadata) {
		c.set("institution_metadata", jsonArg(metadata))
	}
	if symbolKeyedChange(b.RawPayload, snapshot) {
		encrypted, err := r.encryptJSON(snapshot)
		if err != nil {
			return err
		}
		c.set("raw_payload", encrypted)
	}
	if c.empty() {
		return nil
	}
	if blank(name) || blank(uid) {
		return &SyncError{Message: "Validation failed: Name can't be blank, Uid can't be blank"}
	}
	var taken bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM enable_banking_accounts WHERE enable_banking_item_id = $1 AND uid = $2 AND id <> $3)`,
		b.ItemID, rubyToS(uid), b.ID).Scan(&taken)
	if err != nil {
		return err
	}
	if taken {
		return &SyncError{Message: "Validation failed: Uid has already been taken"}
	}
	return c.update(ctx, db, "enable_banking_accounts", b.ID, r.now())
}

func stringOrNil(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// accountSnapshotName is build_account_name.
func accountSnapshotName(name, iban any) string {
	if present(name) {
		return rubyToS(name)
	}
	if present(iban) {
		text := []rune(rubyToS(iban))
		if len(text) >= 4 {
			return "Account ..." + string(text[len(text)-4:])
		}
		return "Account ..."
	}
	return "Enable Banking Account"
}

// purgeStaleUnlinkedTransactions is purge_stale_unlinked_transactions.
func (i *importer) purgeStaleUnlinkedTransactions(ctx context.Context) error {
	r := i.r
	cutoff := r.opts.Now().In(r.loc).AddDate(0, 0, -unlinkedRetentionDays)
	_, err := r.pool.Exec(ctx, `UPDATE enable_banking_accounts SET early_fetched_at = NULL
		WHERE id IN (SELECT eba.id FROM enable_banking_accounts eba
			INNER JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
			INNER JOIN accounts a ON a.id = ap.account_id
			WHERE eba.enable_banking_item_id = $1 AND a.status <> 'pending_deletion' AND eba.early_fetched_at IS NOT NULL)`, r.item.ID)
	if err == nil {
		_, err = r.pool.Exec(ctx, `UPDATE enable_banking_accounts SET raw_transactions_payload = NULL, early_fetched_at = NULL
			WHERE id IN (SELECT eba.id FROM enable_banking_accounts eba
				LEFT JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
				WHERE eba.enable_banking_item_id = $1 AND ap.id IS NULL AND eba.early_fetched_at < $2)`, r.item.ID, cutoff)
	}
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.log.Warn("EnableBankingItem::Importer - Failed to purge unlinked account transactions", "error", err)
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("retention_days", intNumber(unlinkedRetentionDays)).
		Set("error_class", "ActiveRecord::StatementInvalid").
		Set("error_message", truncate(err.Error(), 500, "..."))
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync_error", Level: "warn", Source: importerSource, FamilyID: &r.item.FamilyID, Metadata: metadata,
		Message: "Enable Banking purge of stale early-fetched transactions failed; unlinked accounts keep their raw transactions until a later sync succeeds",
	})
	return nil
}

// handleFullHistoryRequest is handle_full_history_request.
func (i *importer) handleFullHistoryRequest(ctx context.Context) error {
	if err := i.captureFullHistoryRequest(ctx); err != nil {
		return err
	}
	if i.fullHistoryRequestedAt == nil {
		return nil
	}
	if err := i.fetchUnlinkedAccountsAfterAuthorization(ctx); err != nil {
		return err
	}
	if !i.fullHistoryIncomplete {
		return i.clearFullHistoryRequest(ctx, i.fullHistoryRequestedAt)
	}
	return nil
}

func (i *importer) readFullHistoryRequest(ctx context.Context) (*time.Time, error) {
	var requestedAt *time.Time
	err := i.r.pool.QueryRow(ctx, `SELECT full_history_fetch_requested_at FROM enable_banking_items WHERE id = $1 LIMIT 1`, i.r.item.ID).Scan(&requestedAt)
	if err != nil && !isNoRows(err) {
		return nil, fmt.Errorf("full history request: %w", err)
	}
	return requestedAt, nil
}

func (i *importer) newerFullHistoryRequest(ctx context.Context) (bool, error) {
	requestedAt, err := i.readFullHistoryRequest(ctx)
	if err != nil || requestedAt == nil {
		return false, err
	}
	return !equalTimePtr(requestedAt, i.fullHistoryRequestedAt), nil
}

func (i *importer) captureFullHistoryRequest(ctx context.Context) error {
	i.fullHistoryIncomplete = false
	requestedAt, err := i.readFullHistoryRequest(ctx)
	if err != nil {
		return err
	}
	if requestedAt != nil && requestedAt.Before(i.r.opts.Now().Add(-fullHistoryRequestWindow)) {
		i.r.log.Warn("EnableBankingItem::Importer - Dropping a full-history request older than the window", "requested_at", requestedAt)
		if err := i.clearFullHistoryRequest(ctx, requestedAt); err != nil {
			return err
		}
		requestedAt = nil
	}
	i.fullHistoryRequestedAt = requestedAt
	return nil
}

func (i *importer) clearFullHistoryRequest(ctx context.Context, requestedAt *time.Time) error {
	var err error
	if requestedAt == nil {
		_, err = i.r.pool.Exec(ctx, `UPDATE enable_banking_items SET full_history_fetch_requested_at = NULL
			WHERE id = $1 AND full_history_fetch_requested_at IS NULL`, i.r.item.ID)
	} else {
		_, err = i.r.pool.Exec(ctx, `UPDATE enable_banking_items SET full_history_fetch_requested_at = NULL
			WHERE id = $1 AND full_history_fetch_requested_at = $2`, i.r.item.ID, *requestedAt)
	}
	if err != nil {
		return fmt.Errorf("clear full history request: %w", err)
	}
	return nil
}

// fetchUnlinkedAccountsAfterAuthorization is fetch_unlinked_accounts_after_authorization.
func (i *importer) fetchUnlinkedAccountsAfterAuthorization(ctx context.Context) error {
	r := i.r
	accounts, err := r.itemAccounts(ctx, r.pool, `AND ap.id IS NULL AND eba.ignored = false AND eba.raw_transactions_payload IS NULL`)
	if err != nil {
		return err
	}
	for _, b := range accounts {
		now := r.now()
		if err := updateColumns(ctx, r.pool, "enable_banking_accounts", b.ID, []string{"early_fetched_at"}, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			i.fullHistoryIncomplete = true
			i.captureEarlyFetchFailure(ctx, b, err)
			continue
		}
		b.EarlyFetchedAt = &now
		result := i.fetchAndStoreTransactions(ctx, b)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if result.Success {
			if result.Truncated {
				i.earlyFetchTruncated++
			}
			continue
		}
		i.fullHistoryIncomplete = true
		i.captureEarlyFetchFailure(ctx, b, result.Exception)
	}
	return nil
}

func (i *importer) captureEarlyFetchFailure(ctx context.Context, b *bankAccount, failure error) {
	r := i.r
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("enable_banking_account_id", b.ID).
		Set("uid", stringOrNil(b.UID)).
		Set("full_history_requested_at", nil).
		Set("error_class", rubyErrorClass(failure))
	if i.fullHistoryRequestedAt != nil {
		metadata.Set("full_history_requested_at", iso8601(*i.fullHistoryRequestedAt, r.loc))
	}
	var providerErr *enablebanking.Error
	if errors.As(failure, &providerErr) {
		metadata.Set("provider_error", sanitizedProviderError(providerErr))
	}
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync_error", Level: "warn", Source: importerSource, FamilyID: &r.item.FamilyID, Metadata: metadata,
		Message: "Enable Banking transaction fetch after authorization failed for an unlinked account; retried while the full-history request is open",
	})
}

// rubyErrorClass is error.class.name for the errors the importer meets.
func rubyErrorClass(err error) any {
	var providerErr *enablebanking.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &providerErr):
		return "Provider::EnableBanking::EnableBankingError"
	case errors.Is(err, errPaginationTruncated):
		return "EnableBankingItem::Importer::PaginationTruncatedError"
	default:
		return "StandardError"
	}
}

var errPaginationTruncated = errors.New("pagination truncated")

// sanitizedProviderError is sanitized_provider_error.
func sanitizedProviderError(err *enablebanking.Error) *Object {
	metadata := NewObject().Set("error_type", err.Type)
	data, ok := fromStd(err.ResponseData).(*Object)
	if !ok {
		return metadata
	}
	for _, key := range []string{"code", "error", "message"} {
		if present(data.Get(key)) {
			metadata.Set(key, data.Get(key))
		}
	}
	if detail, ok := data.Get("detail").(*Object); ok {
		if present(detail.Get("message")) {
			metadata.Set("detail_message", detail.Get("message"))
		}
		if present(detail.Get("error_name")) {
			metadata.Set("detail_error_name", detail.Get("error_name"))
		}
	}
	return metadata
}

// lastSyncedAt is Syncable#last_synced_at: the latest completed sync's completed_at.
func (i *importer) lastSyncedAt(ctx context.Context) (*time.Time, error) {
	var completedAt *time.Time
	err := i.r.pool.QueryRow(ctx, `SELECT completed_at FROM syncs WHERE syncable_type = 'EnableBankingItem' AND syncable_id = $1
		AND status = 'completed' ORDER BY created_at DESC, id DESC LIMIT 1`, i.r.item.ID).Scan(&completedAt)
	if err != nil && !isNoRows(err) {
		return nil, fmt.Errorf("last synced at: %w", err)
	}
	return completedAt, nil
}

// determineSyncStartDate is determine_sync_start_date.
func (i *importer) determineSyncStartDate(ctx context.Context, b *bankAccount) (*Date, error) {
	today := i.r.today()
	if b.RawTransactionsPayload == nil {
		if i.r.item.SyncStartDate == nil {
			return nil, nil
		}
		return datePtr(minDate(*i.r.item.SyncStartDate, today)), nil
	}
	newest := newestStoredTransactionDate(b)
	storedRowStart := today.addDays(-storedRowLookbackDays)
	if newest != nil {
		storedRowStart = maxDate(newest.addDays(-7), storedRowStart)
	}
	start := storedRowStart
	lastSynced, err := i.lastSyncedAt(ctx)
	if err != nil {
		return nil, err
	}
	if lastSynced != nil {
		start = minDate(newDate(lastSynced.In(i.r.loc)).addDays(-7), storedRowStart)
	}
	if i.r.item.SyncStartDate != nil {
		start = maxDate(start, *i.r.item.SyncStartDate)
	}
	return datePtr(minDate(start, today)), nil
}

// newestStoredTransactionDate is newest_stored_transaction_date.
func newestStoredTransactionDate(b *bankAccount) *Date {
	var newest *Date
	for _, tx := range b.rawTransactions() {
		value := or(tx.Get("booking_date"), tx.Get("value_date"), tx.Get("transaction_date"))
		if !present(value) {
			continue
		}
		date, err := rubyDateParse(rubyToS(value))
		if err != nil {
			continue
		}
		if newest == nil || date.after(*newest) {
			newest = datePtr(date)
		}
	}
	return newest
}
