package api

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

//go:embed transfer_candidates.sql
var transferCandidatesSQL string

const transferHintDateWindow = 2

// transferHints is Family#transaction_ids_with_transfer_candidates: the
// entries on this page that could be one side of a transfer.
func (s *Server) transferHints(ctx context.Context, current *Current, page []transactionJSON) ([]string, error) {
	unmatched := []string{}
	for _, t := range page {
		if !t.Transfer && !t.hasTransferRecord {
			unmatched = append(unmatched, t.transactionID)
		}
	}
	hints := []string{}
	if len(unmatched) == 0 {
		return hints, nil
	}
	pairs, err := s.transferCandidates(ctx, current, unmatched)
	if err != nil || len(pairs) == 0 {
		return hints, err
	}
	hinted, err := s.hintablePairs(ctx, current, pairs)
	if err != nil {
		return nil, err
	}
	for _, t := range page {
		if hinted[t.transactionID] {
			hints = append(hints, t.ID)
		}
	}
	return hints, nil
}

type transferPair struct{ inflow, outflow string }

func (s *Server) transferCandidates(ctx context.Context, current *Current, transactionIDs []string) ([]transferPair, error) {
	window, err := s.queries.TransactionDateRange(ctx, transactionIDs)
	if err != nil {
		return nil, fmt.Errorf("transfer window: %w", err)
	}
	if !window.First.Valid {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, transferCandidatesSQL, pgx.NamedArgs{
		"family_id":       current.Family.ID,
		"family_currency": primaryCurrency(current.Family.Currency),
		"transaction_ids": transactionIDs,
		"window_start":    pgDate(window.First).addDays(-transferHintDateWindow).pg(),
		"window_end":      pgDate(window.Last).addDays(transferHintDateWindow).pg(),
	})
	if err != nil {
		return nil, fmt.Errorf("transfer candidates: %w", err)
	}
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (transferPair, error) {
		values, err := row.Values()
		if err != nil {
			return transferPair{}, err
		}
		return transferPair{uuidString(values[0]), uuidString(values[1])}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read transfer candidates: %w", err)
	}
	return pairs, nil
}

// The hint only offers pairs with the same category whose both accounts
// the user may write to.
func (s *Server) hintablePairs(ctx context.Context, current *Current, pairs []transferPair) (map[string]bool, error) {
	offered, err := s.hintCandidatePairs(ctx, current, pairs)
	if err != nil {
		return nil, err
	}
	hinted := map[string]bool{}
	for _, p := range offered {
		hinted[p.inflow], hinted[p.outflow] = true, true
	}
	return hinted, nil
}

// hintCandidatePairs is Family#transfer_hint_candidates given the
// candidates: the pairs the hint offers, in their order.
func (s *Server) hintCandidatePairs(ctx context.Context, current *Current, pairs []transferPair) ([]transferPair, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	legIDs := []string{}
	for _, p := range pairs {
		legIDs = append(legIDs, p.inflow, p.outflow)
	}
	legs, err := s.queries.TransferLegs(ctx, legIDs)
	if err != nil {
		return nil, fmt.Errorf("transfer legs: %w", err)
	}
	writable, err := s.queries.WritableAccountIDs(ctx, store.WritableAccountIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		return nil, fmt.Errorf("writable accounts: %w", err)
	}
	canWrite := map[string]bool{}
	for _, id := range writable {
		canWrite[id] = true
	}
	byID := map[string]store.TransferLegsRow{}
	for _, leg := range legs {
		byID[leg.ID] = leg
	}
	offered := []transferPair{}
	for _, p := range pairs {
		in, out := byID[p.inflow], byID[p.outflow]
		if deref(in.CategoryID) == deref(out.CategoryID) && canWrite[in.AccountID] && canWrite[out.AccountID] {
			offered = append(offered, p)
		}
	}
	return offered, nil
}

func uuidString(value any) string {
	if bytes, ok := value.([16]byte); ok {
		h := fmt.Sprintf("%x", bytes[:])
		return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	}
	return fmt.Sprint(value)
}

// Family#primary_currency_code
func primaryCurrency(currency *string) string {
	if code := strings.ToUpper(strings.TrimSpace(deref(currency))); code != "" {
		return code
	}
	return "USD"
}

type brandfetchSettings struct {
	clientID string
	size     int
}

var brandfetchURLPattern = regexp.MustCompile(`(https://cdn\.brandfetch\.io/[^?]+/icon/fallback/lettermark/)w/\d+/h/\d+(\?c=.+)`)
var brandfetchClientPattern = regexp.MustCompile(`\?c=[^&]*`)

// Setting.brand_fetch_client_id and brand_fetch_high_res_logos: a stored
// setting wins over the environment.
func (s *Server) loadBrandfetch(ctx context.Context) (brandfetchSettings, error) {
	clientID, err := s.setting(ctx, "brand_fetch_client_id", os.Getenv("BRAND_FETCH_CLIENT_ID"))
	if err != nil {
		return brandfetchSettings{}, err
	}
	highRes, err := s.setting(ctx, "brand_fetch_high_res_logos", strconv.FormatBool(os.Getenv("BRAND_FETCH_HIGH_RES_LOGOS") == "true"))
	if err != nil {
		return brandfetchSettings{}, err
	}
	size := 40
	if highRes == "true" {
		size = 120
	}
	return brandfetchSettings{clientID: clientID, size: size}, nil
}

// setting reads a rails-settings-cached value, stored as a YAML scalar.
func (s *Server) setting(ctx context.Context, name, fallback string) (string, error) {
	value, err := s.queries.GetSetting(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return fallback, nil
	}
	if err != nil {
		return "", fmt.Errorf("setting %s: %w", name, err)
	}
	if value == nil {
		return fallback, nil
	}
	scalar := strings.TrimSpace(strings.TrimPrefix(*value, "---"))
	return strings.Trim(strings.TrimSuffix(scalar, "..."), `"' `+"\n"), nil
}

// Setting.transform_brand_fetch_url
func (b brandfetchSettings) transform(url *string) *string {
	if url == nil || !brandfetchURLPattern.MatchString(*url) {
		return url
	}
	out := brandfetchURLPattern.ReplaceAllString(*url, fmt.Sprintf("${1}w/%d/h/%d${2}", b.size, b.size))
	if b.clientID != "" {
		out = brandfetchClientPattern.ReplaceAllLiteralString(out, "?c="+b.clientID)
	}
	return &out
}
