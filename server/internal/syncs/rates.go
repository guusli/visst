package syncs

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/exchangerates"
)

// ratesConn is the session as exchangerates sees it: the open transaction
// or the connection, and after_all_transactions_commit.
type ratesConn struct{ s *session }

func (c ratesConn) DB() exchangerates.DB { return c.s.db() }

func (c ratesConn) AfterCommit(ctx context.Context, work func(context.Context) error) error {
	return c.s.afterCommitOnce(ctx, "", work)
}

// rates is the exchange rate service in the run's zone; nil without one.
func (l *lifecycle) rates() *exchangerates.Run {
	if l.config.ExchangeRates == nil {
		return nil
	}
	return &exchangerates.Run{
		Service: l.config.ExchangeRates,
		Conn:    ratesConn{s: l.s},
		Zone:    exchangerates.Zone{Location: l.zone.Location, Name: l.zone.Name},
		Now:     l.s.clock,
	}
}

// importAccountMarketData is Account::Syncer#import_market_data: a failure
// is logged and the sync goes on, as Rails rescues it.
func (l *lifecycle) importAccountMarketData(ctx context.Context, run *exchangerates.Run, accountID string) {
	if err := run.ImportAccountRates(ctx, accountID); err != nil {
		slog.Error("Error syncing market data for account", "account", accountID, "err", err)
	}
}

// fetchRate is the provider step of find_or_fetch_rate for the balance
// calculation; nil without the service.
func (l *lifecycle) fetchRate(run *exchangerates.Run) balance.RateFetcher {
	if run == nil {
		return nil
	}
	return run.FetchRate
}

// ExchangeRateBalanceRefreshJob is one execution of the job: the rates a
// write stored and the zone it was enqueued in.
type ExchangeRateBalanceRefreshJob struct {
	Rates    []exchangerates.StoredRate
	Timezone string
}

// PerformExchangeRateBalanceRefreshJob is ExchangeRate::BalanceRefresh.schedule:
// each affected visible account's running sync is asked for a full resync
// when it finishes, or the account syncs from its earliest affected date.
func (r *Runner) PerformExchangeRateBalanceRefreshJob(ctx context.Context, conn *pgx.Conn, job ExchangeRateBalanceRefreshJob) error {
	l := r.newLifecycle(conn)
	if job.Timezone != "" {
		l.zone = r.config.Zones(&job.Timezone)
	}
	today := balance.DateIn(l.s.clock(), l.zone.Location)
	targets, err := exchangerates.BalanceRefreshTargets(ctx, l.s.db(), job.Rates, today)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := l.refreshAccountBalances(ctx, target); err != nil {
			return err
		}
	}
	return nil
}

// refreshAccountBalances is BalanceRefresh#refresh.
func (l *lifecycle) refreshAccountBalances(ctx context.Context, target exchangerates.AccountRefresh) error {
	flagged, err := l.flagRunningSyncForFullResync(ctx, target.AccountID)
	if err != nil || flagged {
		return err
	}
	_, err = l.syncLater(ctx, targetAccount(target.AccountID), syncRequest{WindowStart: pgDateOf(target.Date)})
	return err
}

// flagRunningSyncForFullResync is the account's visible running sync, under
// its lock, flagged with full_resync_requested.
func (l *lifecycle) flagRunningSyncForFullResync(ctx context.Context, accountID string) (bool, error) {
	now := l.s.now()
	var runningID string
	err := l.s.db().QueryRow(ctx, `SELECT "syncs"."id" FROM "syncs"
		WHERE "syncs"."syncable_id" = $1 AND "syncs"."syncable_type" = 'Account' AND (syncs.status IN ('pending','syncing'))
		  AND (syncs.created_at > $2) AND "syncs"."cancel_requested_at" IS NULL AND "syncs"."status" = 'syncing'
		ORDER BY "syncs"."id" ASC LIMIT 1`, accountID, ts(now.Add(-visibleFor))).Scan(&runningID)
	if isNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	flagged := false
	err = l.s.transaction(ctx, func() error {
		running, err := scanRecord(l.s.db().QueryRow(ctx, `SELECT `+recordColumns+` FROM syncs WHERE id = $1 LIMIT 1 FOR UPDATE`, runningID))
		if err != nil {
			return err
		}
		if running.Status != StatusSyncing {
			return nil
		}
		flagged = true
		if !running.FullResyncRequested {
			if _, err := l.s.db().Exec(ctx, `UPDATE syncs SET full_resync_requested = TRUE, updated_at = $2 WHERE id = $1`, runningID, ts(l.s.now())); err != nil {
				return err
			}
		}
		return l.syncSaved(ctx, running)
	})
	return flagged, err
}

// ImportMarketDataJob is one execution of the job: MarketDataImporter's
// mode and clear_cache, in the zone it was enqueued in.
type ImportMarketDataJob struct {
	Mode       string
	ClearCache bool
	Timezone   string
}

// PerformImportMarketDataJob is ImportMarketDataJob#perform.
func (r *Runner) PerformImportMarketDataJob(ctx context.Context, conn *pgx.Conn, job ImportMarketDataJob) error {
	l := r.newLifecycle(conn)
	if job.Timezone != "" {
		l.zone = r.config.Zones(&job.Timezone)
	}
	run := l.rates()
	if run == nil {
		return errNoExchangeRates
	}
	mode := job.Mode
	if mode == "" {
		mode = "full"
	}
	return run.ImportMarketData(ctx, mode, job.ClearCache)
}

var errNoExchangeRates = errors.New("no exchange rate service is wired (syncs.Config.ExchangeRates)")

func targetAccount(id string) target { return target{Type: TypeAccount, ID: id} }

func pgDateOf(d balance.Date) pgtype.Date { return pgtype.Date{Time: d.Time(), Valid: true} }
