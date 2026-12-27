package ebimport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/api"
)

var _ api.BankAuthorizer = (*ItemImporter)(nil)

// CompleteAuthorization exchanges the code the bank sent the user back with
// for a session, and stores the session and its accounts on the connection.
func (im *ItemImporter) CompleteAuthorization(ctx context.Context, pool *pgxpool.Pool, itemID, code string) error {
	r := newAuthorizationRun(pool, im.Options)
	item, err := r.loadItem(ctx, pool, itemID)
	if err != nil {
		return err
	}
	r.item = item
	provider, err := r.enableBankingProvider()
	if err != nil {
		return err
	}
	if provider == nil {
		return fmt.Errorf("enable banking item %s has no credentials", itemID)
	}
	text, err := provider.CreateSession(ctx, code)
	if err != nil {
		return err
	}
	parsed, err := parseJSON([]byte(text))
	if err != nil {
		return err
	}
	session, ok := parsed.(*Object)
	if !ok || blank(session.Get("session_id")) {
		return errors.New("enable banking gave no session")
	}
	return r.storeSession(ctx, session)
}

func newAuthorizationRun(pool *pgxpool.Pool, opts Options) *run {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.ConsentDays <= 0 {
		opts.ConsentDays = consentDaysFromEnv()
	}
	return &run{pool: pool, opts: opts, log: opts.Logger, loc: time.UTC}
}

// storeSession saves the session first, on its own: the code works once, so
// a failure to store the accounts must not lose it. A later sync reads the
// accounts again.
func (r *run) storeSession(ctx context.Context, session *Object) error {
	expiresAt, err := r.sessionExpiry(ctx, session)
	if err != nil {
		return err
	}
	encrypted, err := r.encryptText(ptr(rubyToS(session.Get("session_id"))), true)
	if err != nil {
		return err
	}
	c := changes{}
	c.set("session_id", encrypted)
	c.set("session_expires_at", expiresAt)
	c.set("authorization_id", nil)
	c.set("requested_consent_valid_until", nil)
	c.set("status", "good")
	if err := c.update(ctx, r.pool, "enable_banking_items", r.item.ID, r.now()); err != nil {
		return err
	}
	return inTx(ctx, r.pool, func(tx pgx.Tx) error {
		accounts, _ := session.Get("accounts").([]any)
		for _, data := range accounts {
			if err := r.storeSessionAccount(ctx, tx, data); err != nil {
				return err
			}
		}
		// A sync created from here on also fetches the accounts that are not
		// linked, while the bank still serves full history. The time is read
		// under the lock a new sync waits for, so no sync is newer than a
		// request it did not see.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM enable_banking_items WHERE id = $1 FOR NO KEY UPDATE`, r.item.ID); err != nil {
			return fmt.Errorf("lock enable banking item: %w", err)
		}
		request := changes{}
		request.set("full_history_fetch_requested_at", r.now())
		return request.update(ctx, tx, "enable_banking_items", r.item.ID, r.now())
	})
}

// sessionExpiry is what the bank answered, else what was asked for.
func (r *run) sessionExpiry(ctx context.Context, session *Object) (time.Time, error) {
	if validUntil := dig(session, "access", "valid_until"); !blank(validUntil) {
		parsed, err := zoneParse(rubyToS(validUntil), r.loc)
		if err == nil {
			return railsTime(parsed), nil
		}
		r.log.Warn("enable banking session expiry not read", "item", r.item.ID, "err", err)
	}
	var requested *time.Time
	err := r.pool.QueryRow(ctx, `SELECT requested_consent_valid_until FROM enable_banking_items WHERE id = $1`, r.item.ID).Scan(&requested)
	if err != nil {
		return time.Time{}, fmt.Errorf("requested consent: %w", err)
	}
	if requested != nil {
		return *requested, nil
	}
	return railsTime(r.opts.Now().AddDate(0, 0, r.opts.ConsentDays)), nil
}

// storeSessionAccount finds the account by its hash, which stays the same
// across sessions. An ignored account only gets its new identifiers.
func (r *run) storeSessionAccount(ctx context.Context, tx pgx.Tx, data any) error {
	snapshot, ok := data.(*Object)
	if !ok {
		return nil
	}
	uid := or(snapshot.Get("identification_hash"), snapshot.Get("uid"))
	if blank(uid) {
		return nil
	}
	i := newImporter(r)
	stored, err := i.findAccountByHash(ctx, tx, uid)
	if err != nil {
		return err
	}
	if stored == nil {
		if stored, err = r.insertBankAccount(ctx, tx, rubyToS(uid)); err != nil {
			return err
		}
	}
	if !stored.Ignored {
		return i.writeAccountSnapshot(ctx, tx, stored, snapshot)
	}
	c := changes{}
	c.set("account_id", rubyToS(snapshot.Get("uid")))
	if hashes := snapshot.Get("identification_hashes"); truthy(hashes) {
		c.set("identification_hashes", jsonArg(hashes))
	}
	return c.update(ctx, tx, "enable_banking_accounts", stored.ID, r.now())
}

func (r *run) insertBankAccount(ctx context.Context, tx pgx.Tx, uid string) (*bankAccount, error) {
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO enable_banking_accounts (enable_banking_item_id, uid, created_at, updated_at)
		VALUES ($1, $2, $3, $3) RETURNING id`, r.item.ID, uid, r.now()).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("insert enable banking account: %w", err)
	}
	return r.reloadBankAccount(ctx, tx, id, false)
}
