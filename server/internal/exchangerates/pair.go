package exchangerates

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
)

// pairRow is an exchange_rate_pairs row.
type pairRow struct {
	id                  string
	providerName        *string
	firstProviderRateOn *balance.Date
}

// forPair is ExchangeRatePair.for_pair: the pair's row, created when
// missing, its first provider date cleared when another provider set it.
func (r *Run) forPair(ctx context.Context, from, to string) (pairRow, error) {
	pair, err := r.findOrCreatePair(ctx, from, to)
	if err != nil {
		return pair, err
	}
	if (pair.providerName == nil || *pair.providerName != ProviderName) && pair.firstProviderRateOn != nil {
		_, err := r.db().Exec(ctx, `UPDATE "exchange_rate_pairs" SET "first_provider_rate_on" = NULL, "provider_name" = $2, "updated_at" = $3
			WHERE "exchange_rate_pairs"."id" = $1 AND "exchange_rate_pairs"."provider_name" != $2`, pair.id, ProviderName, ts(r.now()))
		if err != nil {
			return pair, wrap(err, "reset exchange rate pair %s/%s", from, to)
		}
		return r.findPair(ctx, from, to)
	}
	return pair, nil
}

func (r *Run) findOrCreatePair(ctx context.Context, from, to string) (pairRow, error) {
	pair, err := r.findPair(ctx, from, to)
	if !errors.Is(err, pgx.ErrNoRows) {
		return pair, err
	}
	now := ts(r.now())
	_, err = r.db().Exec(ctx, `INSERT INTO "exchange_rate_pairs" ("created_at", "first_provider_rate_on", "from_currency", "provider_name", "quoted_directly", "to_currency", "updated_at")
		VALUES ($1, NULL, $2, NULL, FALSE, $3, $1) ON CONFLICT DO NOTHING`, now, from, to)
	if err != nil {
		return pair, wrap(err, "create exchange rate pair %s/%s", from, to)
	}
	return r.findPair(ctx, from, to)
}

func (r *Run) findPair(ctx context.Context, from, to string) (pairRow, error) {
	var pair pairRow
	var first pgtype.Date
	err := r.db().QueryRow(ctx, `SELECT id, provider_name, first_provider_rate_on FROM "exchange_rate_pairs"
		WHERE "from_currency" = $1 AND "to_currency" = $2 LIMIT 1`, from, to).Scan(&pair.id, &pair.providerName, &first)
	if errors.Is(err, pgx.ErrNoRows) {
		return pair, err
	}
	if err != nil {
		return pair, wrap(err, "exchange rate pair %s/%s", from, to)
	}
	if first.Valid {
		date := balance.DateIn(first.Time, first.Time.Location())
		pair.firstProviderRateOn = &date
	}
	return pair, nil
}

// recordFirstProviderRateOn is ExchangeRatePair.record_first_provider_rate_on:
// the earliest date the provider has a rate for, never moved later.
func (r *Run) recordFirstProviderRateOn(ctx context.Context, from, to string, date balance.Date) error {
	pair, err := r.forPair(ctx, from, to)
	if err != nil {
		return err
	}
	_, err = r.db().Exec(ctx, `UPDATE "exchange_rate_pairs" SET "first_provider_rate_on" = $2::date, "provider_name" = $3, "updated_at" = $4
		WHERE "exchange_rate_pairs"."id" = $1 AND (first_provider_rate_on IS NULL OR first_provider_rate_on > $2::date)`,
		pair.id, date.String(), ProviderName, ts(r.now()))
	return wrap(err, "record first provider rate of %s/%s", from, to)
}
