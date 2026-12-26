package syncs

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode"
)

// BrandFetch is Setting.brand_fetch_client_id and brand_fetch_logo_size.
type BrandFetch func(ctx context.Context) (clientID string, size int, err error)

const missingLogoMerchantsSQL = `SELECT merchants.id, merchants.website_url FROM merchants
	WHERE merchants.type = 'ProviderMerchant'
	  AND merchants.id IN (SELECT transactions.merchant_id FROM transactions
	    JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
	    JOIN accounts ON accounts.id = entries.account_id
	    WHERE accounts.family_id = $1)
	  AND NOT (merchants.website_url IS NULL OR merchants.website_url = '')
	  AND (merchants.logo_url IS NULL OR merchants.logo_url = '')
	ORDER BY merchants.id`

// safeWebsite is the part of website URLs Go reads as Ruby's URI does:
// optional http(s) scheme, a plain host name, optional port and a plain path.
var safeWebsite = regexp.MustCompile(`^(https?://)?([A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*)(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$`)

// unreadableLogoWebsites is true when Brandfetch is set up and the family's
// post-sync would generate a logo from a website outside safeWebsite.
func (l *lifecycle) unreadableLogoWebsites(ctx context.Context, familyID string) (bool, error) {
	if l.config.BrandFetch == nil {
		return false, nil
	}
	clientID, _, err := l.config.BrandFetch(ctx)
	if err != nil {
		return false, err
	}
	if rubyBlank(clientID) {
		return false, nil
	}
	merchants, err := l.missingLogoMerchants(ctx, familyID)
	if err != nil {
		return false, err
	}
	for _, merchant := range merchants {
		if !safeWebsite.MatchString(merchant.website) {
			return true, nil
		}
	}
	return false, nil
}

type logoMerchant struct {
	id      string
	website string
}

func (l *lifecycle) missingLogoMerchants(ctx context.Context, familyID string) ([]logoMerchant, error) {
	rows, err := l.s.db().Query(ctx, missingLogoMerchantsSQL, familyID)
	if err != nil {
		return nil, fmt.Errorf("merchants missing logos: %w", err)
	}
	defer rows.Close()
	var merchants []logoMerchant
	for rows.Next() {
		var merchant logoMerchant
		if err := rows.Scan(&merchant.id, &merchant.website); err != nil {
			return nil, err
		}
		merchants = append(merchants, merchant)
	}
	return merchants, rows.Err()
}

// backfillProviderMerchantLogos is Family#backfill_provider_merchant_logos
// (ProviderMerchant.backfill_logos): Brandfetch logo URLs for the family's
// provider merchants that have a website but no logo. Failures are logged,
// as in Rails.
func (l *lifecycle) backfillProviderMerchantLogos(ctx context.Context, familyID string) {
	if err := l.backfillLogos(ctx, familyID); err != nil {
		slog.Error("backfill provider merchant logos", "family", familyID, "err", err)
	}
}

func (l *lifecycle) backfillLogos(ctx context.Context, familyID string) error {
	if l.config.BrandFetch == nil {
		return nil
	}
	clientID, size, err := l.config.BrandFetch(ctx)
	if err != nil || rubyBlank(clientID) {
		return err
	}
	merchants, err := l.missingLogoMerchants(ctx, familyID)
	if err != nil {
		return err
	}
	for _, merchant := range merchants {
		if err := l.s.transaction(ctx, func() error { return l.backfillLogo(ctx, merchant.id, clientID, size) }); err != nil {
			return err
		}
	}
	return nil
}

// backfillLogo is merchant.with_lock { merchant.save! if logo_url.blank? }:
// the validations, then generate_logo_url_from_website before saving.
func (l *lifecycle) backfillLogo(ctx context.Context, id, clientID string, size int) error {
	db := l.s.db()
	var name, source, website, logo, color *string
	err := db.QueryRow(ctx, `SELECT name, source, website_url, logo_url, color FROM merchants WHERE id = $1 LIMIT 1 FOR UPDATE`, id).
		Scan(&name, &source, &website, &logo, &color)
	if err != nil {
		return fmt.Errorf("lock merchant %s: %w", id, err)
	}
	if logo != nil && !rubyBlank(*logo) {
		return nil
	}
	invalid, err := l.merchantInvalid(ctx, id, name, source)
	if err != nil {
		return err
	}
	if invalid != "" {
		slog.Warn("failed to backfill logo for merchant", "merchant", id, "err", invalid)
		return nil
	}
	newLogo := logo
	if website != nil && !rubyBlank(*website) {
		newLogo = nil
		if url, ok := brandfetchIconURL(*website, clientID, size); ok {
			newLogo = &url
		}
	}
	if sameString(newLogo, logo) && color == nil {
		return nil
	}
	_, err = db.Exec(ctx, `UPDATE merchants SET logo_url = $2, color = NULL, updated_at = $3 WHERE id = $1`, id, newLogo, ts(l.s.now()))
	if err != nil {
		return fmt.Errorf("save merchant %s: %w", id, err)
	}
	return nil
}

// merchantInvalid is ProviderMerchant's validations: the message of the
// first failure, or "".
func (l *lifecycle) merchantInvalid(ctx context.Context, id string, name, source *string) (string, error) {
	if name == nil || rubyBlank(*name) {
		return "Name can't be blank", nil
	}
	if *name == "__no_merchant__" {
		return "Name is reserved", nil
	}
	if source == nil || rubyBlank(*source) {
		return "Source can't be blank", nil
	}
	var taken bool
	err := l.s.db().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM merchants WHERE merchants.type = 'ProviderMerchant'
		AND merchants.name = $1 AND merchants.id <> $2 AND merchants.source = $3)`, *name, id, *source).Scan(&taken)
	if err != nil {
		return "", fmt.Errorf("merchant name uniqueness: %w", err)
	}
	if taken {
		return "Name has already been taken", nil
	}
	return "", nil
}

// brandfetchIconURL is Setting.brand_fetch_icon_url(extract_domain(website)),
// for websites in safeWebsite.
func brandfetchIconURL(website, clientID string, size int) (string, bool) {
	match := safeWebsite.FindStringSubmatch(website)
	if match == nil {
		return "", false
	}
	host := strings.TrimPrefix(match[2], "www.")
	if host == "" {
		return "", false
	}
	return fmt.Sprintf("https://cdn.brandfetch.io/%s/icon/fallback/lettermark/w/%d/h/%d?c=%s", host, size, size, clientID), true
}

func sameString(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// rubyBlank is String#blank?.
func rubyBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}
