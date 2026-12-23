package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const (
	familyMerchantType   = "FamilyMerchant"
	merchantReservedName = "__no_merchant__"
)

// What FamilyMerchant#extract_domain reads the same way as Ruby's URI.parse;
// any other website goes to Rails when a Brandfetch logo is made from it.
var websiteHostPattern = regexp.MustCompile(`^https?://([A-Za-z0-9.-]+)(?::[0-9]*)?(?:[/?][A-Za-z0-9\-._~:/?@!$&'()*+,;=]*)?(?:#[A-Za-z0-9\-._~:/?@!$&'()*+,;=]*)?$`)

type merchantRecord struct {
	ID           string
	Name         string
	Type         string
	FamilyID     *string
	Color        *string
	WebsiteURL   *string
	LogoURL      *string
	UploadedLogo bool
}

func newMerchantRecord(row store.GetMerchantRow) merchantRecord {
	return merchantRecord{
		ID: row.ID, Name: row.Name, Type: row.Type, FamilyID: row.FamilyID, Color: row.Color,
		WebsiteURL: row.WebsiteUrl, LogoURL: row.LogoUrl, UploadedLogo: row.UploadedLogo,
	}
}

func (m merchantRecord) own() bool { return m.Type == familyMerchantType }

// json is BaseController#merchant_json. ProviderMerchant#color is always nil.
func (m merchantRecord) json(brandfetch brandfetchSettings) merchantJSON {
	color := m.Color
	if !m.own() {
		color = nil
	}
	return merchantJSON{
		ID: m.ID, Name: m.Name, LogoURL: brandfetch.transform(presence(m.LogoURL)), Own: m.own(),
		Color: color, WebsiteURL: presence(m.WebsiteURL), UploadedLogo: m.UploadedLogo,
	}
}

type merchantChanges struct {
	nameAndColor
	websiteSet bool
	website    *string
}

// merchantChanges is MerchantsController#requested_changes.
func requestedMerchantChanges(params writeParams, create bool) (merchantChanges, error) {
	base, err := params.nameAndColor(create)
	if err != nil {
		return merchantChanges{}, err
	}
	changes := merchantChanges{nameAndColor: base}
	if !params.has("website_url") {
		return changes, nil
	}
	changes.websiteSet = true
	if params.isNull("website_url") {
		return changes, nil
	}
	website, err := params.text("website_url")
	if err != nil {
		return changes, err
	}
	changes.website = rubyPresence(stringPtr(rubyStrip(website)))
	return changes, nil
}

func (s *Server) createMerchant(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	changes, err := requestedMerchantChanges(paramsFrom(ctx), true)
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	brandfetch, err := s.loadBrandfetch(ctx)
	if err != nil {
		internalError(w, r, err)
		return
	}
	created := merchantRecord{Name: *changes.name, Type: familyMerchantType, FamilyID: &current.Family.ID, Color: changes.color, WebsiteURL: changes.website}
	err = s.inTx(ctx, func(q *store.Queries) error {
		return saveFamilyMerchant(ctx, q, brandfetch, &created, nil)
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created.json(brandfetch))
}

func (s *Server) updateMerchant(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	changes, err := requestedMerchantChanges(paramsFrom(ctx), false)
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	brandfetch, err := s.loadBrandfetch(ctx)
	if err != nil {
		internalError(w, r, err)
		return
	}
	var result merchantRecord
	err = s.inTx(ctx, func(q *store.Queries) error {
		merchant, err := s.manageableMerchant(ctx, q, current, r.PathValue("id"))
		if err != nil {
			return err
		}
		if merchant.UploadedLogo {
			return errLeaveToRails
		}
		result = merchant
		if merchant.own() {
			result.apply(changes)
			return saveFamilyMerchant(ctx, q, brandfetch, &result, &merchant)
		}
		if !providerMerchantChanged(merchant, changes) {
			return nil
		}
		result, err = convertToFamilyMerchant(ctx, q, brandfetch, current, merchant, changes)
		return err
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result.json(brandfetch))
}

func (m *merchantRecord) apply(changes merchantChanges) {
	if changes.name != nil {
		m.Name = *changes.name
	}
	if changes.color != nil {
		m.Color = changes.color
	}
	if changes.websiteSet {
		m.WebsiteURL = changes.website
	}
}

// changes.any? { |field, value| value.presence != merchant.public_send(field).presence }
func providerMerchantChanged(merchant merchantRecord, changes merchantChanges) bool {
	if changes.name != nil && !sameString(rubyPresence(changes.name), rubyPresence(&merchant.Name)) {
		return true
	}
	if changes.color != nil && rubyPresence(changes.color) != nil {
		return true
	}
	return changes.websiteSet && !sameString(changes.website, rubyPresence(merchant.WebsiteURL))
}

// ProviderMerchant#convert_to_family_merchant_for
func convertToFamilyMerchant(ctx context.Context, q *store.Queries, brandfetch brandfetchSettings, current *Current, provider merchantRecord, changes merchantChanges) (merchantRecord, error) {
	name := provider.Name
	if changes.name != nil && !rubyBlank(*changes.name) {
		name = *changes.name
	}
	familyMerchant, err := findOrCreateFamilyMerchant(ctx, q, brandfetch, current, provider, name, changes)
	if err != nil {
		return familyMerchant, err
	}
	return familyMerchant, moveFamilyMerchantTransactions(ctx, q, current, provider.ID, &familyMerchant.ID)
}

// FamilyMerchant.find_or_create_with_name, then the submitted attributes on
// a merchant it reused.
func findOrCreateFamilyMerchant(ctx context.Context, q *store.Queries, brandfetch brandfetchSettings, current *Current, provider merchantRecord, name string, changes merchantChanges) (merchantRecord, error) {
	row, err := q.FindFamilyMerchantByName(ctx, store.FindFamilyMerchantByNameParams{FamilyID: &current.Family.ID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		created := merchantRecord{Name: name, Type: familyMerchantType, FamilyID: &current.Family.ID, Color: rubyPresence(changes.color), WebsiteURL: provider.WebsiteURL}
		if created.Color == nil {
			created.Color = stringPtr(randomColor())
		}
		if changes.websiteSet {
			created.WebsiteURL = changes.website
		}
		return created, saveFamilyMerchant(ctx, q, brandfetch, &created, nil)
	}
	if err != nil {
		return merchantRecord{}, fmt.Errorf("find family merchant: %w", err)
	}
	existing := newMerchantRecord(store.GetMerchantRow(row))
	if existing.UploadedLogo {
		return existing, errLeaveToRails
	}
	reuse := merchantChanges{websiteSet: changes.websiteSet, website: changes.website}
	if rubyPresence(changes.color) != nil {
		reuse.color = changes.color
	}
	if !reuse.websiteSet && reuse.color == nil {
		return existing, nil
	}
	reused := existing
	reused.apply(reuse)
	return reused, saveFamilyMerchant(ctx, q, brandfetch, &reused, &existing)
}

// saveFamilyMerchant is FamilyMerchant#save! of m: set_default_color, the
// validations, generate_logo_url_from_website, then the insert, or the
// update when anything changed from existing.
func saveFamilyMerchant(ctx context.Context, q *store.Queries, brandfetch brandfetchSettings, m *merchantRecord, existing *merchantRecord) error {
	if m.Color == nil || !hexColorPattern.MatchString(*m.Color) {
		m.Color = stringPtr(randomColor())
	}
	if err := validateFamilyMerchant(ctx, q, *m, existing); err != nil {
		return err
	}
	if err := generateMerchantLogoURL(brandfetch, m, existing); err != nil {
		return err
	}
	now := pgTimestamp(railsNow())
	if existing == nil {
		id, err := q.InsertFamilyMerchant(ctx, store.InsertFamilyMerchantParams{
			Name: m.Name, Color: m.Color, WebsiteUrl: m.WebsiteURL, LogoUrl: m.LogoURL, FamilyID: m.FamilyID, Now: now,
		})
		if err != nil {
			return fmt.Errorf("insert merchant: %w", err)
		}
		m.ID = id
		return nil
	}
	if m.Name == existing.Name && sameString(m.Color, existing.Color) && sameString(m.WebsiteURL, existing.WebsiteURL) && sameString(m.LogoURL, existing.LogoURL) {
		return nil
	}
	err := q.UpdateMerchant(ctx, store.UpdateMerchantParams{
		ID: m.ID, Name: m.Name, Color: m.Color, WebsiteUrl: m.WebsiteURL, LogoUrl: m.LogoURL, Now: now,
	})
	if err != nil {
		return fmt.Errorf("update merchant: %w", err)
	}
	return nil
}

// FamilyMerchant's validations in their order; the color is always valid
// by then.
func validateFamilyMerchant(ctx context.Context, q *store.Queries, m merchantRecord, existing *merchantRecord) error {
	messages := []string{}
	if rubyBlank(m.Name) {
		messages = append(messages, "Name can't be blank")
	}
	if m.Name == merchantReservedName {
		messages = append(messages, "Name is reserved")
	}
	if existing == nil || existing.Name != m.Name {
		params := store.FamilyMerchantNameTakenParams{FamilyID: m.FamilyID, Name: m.Name}
		if existing != nil {
			params.ExceptID = &existing.ID
		}
		taken, err := q.FamilyMerchantNameTaken(ctx, params)
		if err != nil {
			return fmt.Errorf("merchant name uniqueness: %w", err)
		}
		if taken {
			messages = append(messages, "Name has already been taken")
		}
	}
	if len(messages) > 0 {
		return validationError(messages)
	}
	return nil
}

// FamilyMerchant#generate_logo_url_from_website, when should_generate_logo?.
func generateMerchantLogoURL(brandfetch brandfetchSettings, m *merchantRecord, existing *merchantRecord) error {
	websiteChanged := m.WebsiteURL != nil
	if existing != nil {
		websiteChanged = !sameString(m.WebsiteURL, existing.WebsiteURL)
	}
	websitePresent := rubyPresence(m.WebsiteURL) != nil
	if !websiteChanged && !(websitePresent && rubyPresence(m.LogoURL) == nil) {
		return nil
	}
	switch {
	case websitePresent && !rubyBlank(brandfetch.clientID):
		domain, err := websiteDomain(*m.WebsiteURL)
		if err != nil {
			return err
		}
		m.LogoURL = brandfetch.iconURL(domain)
	case !websitePresent:
		m.LogoURL = nil
	}
	return nil
}

// FamilyMerchant#extract_domain for the websites URI.parse takes.
func websiteDomain(website string) (string, error) {
	normalized := website
	if !strings.HasPrefix(website, "http://") && !strings.HasPrefix(website, "https://") {
		normalized = "https://" + website
	}
	match := websiteHostPattern.FindStringSubmatch(normalized)
	if match == nil {
		return "", errLeaveToRails
	}
	return strings.TrimPrefix(match[1], "www."), nil
}

// Setting.brand_fetch_icon_url(identifier)
func (b brandfetchSettings) iconURL(identifier string) *string {
	if rubyBlank(identifier) || rubyBlank(b.clientID) {
		return nil
	}
	url := fmt.Sprintf("https://cdn.brandfetch.io/%s/icon/fallback/lettermark/w/%d/h/%d?c=%s", identifier, b.size, b.size, b.clientID)
	return &url
}

func (s *Server) destroyMerchant(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	err := s.inTx(ctx, func(q *store.Queries) error {
		merchant, err := s.manageableMerchant(ctx, q, current, r.PathValue("id"))
		if err != nil {
			return err
		}
		if merchant.own() {
			return destroyFamilyMerchant(ctx, q, merchant.ID)
		}
		return unlinkMerchant(ctx, q, current, merchant.ID)
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Merchant#destroy!: its transactions lose it. A logo (purged in a job) and
// rows whose foreign keys stop the delete are left to Rails.
func destroyFamilyMerchant(ctx context.Context, q *store.Queries, id string) error {
	blocked, err := q.MerchantDeleteBlocked(ctx, id)
	if err != nil {
		return fmt.Errorf("merchant references: %w", err)
	}
	if blocked {
		return errLeaveToRails
	}
	if err := q.NullifyMerchantTransactions(ctx, &id); err != nil {
		return fmt.Errorf("nullify merchant transactions: %w", err)
	}
	if err := q.DeleteMerchant(ctx, id); err != nil {
		return fmt.Errorf("delete merchant: %w", err)
	}
	return nil
}

// ProviderMerchant#unlink_from_family
func unlinkMerchant(ctx context.Context, q *store.Queries, current *Current, id string) error {
	if err := moveFamilyMerchantTransactions(ctx, q, current, id, nil); err != nil {
		return err
	}
	err := q.MarkMerchantUnlinked(ctx, store.MarkMerchantUnlinkedParams{FamilyID: current.Family.ID, MerchantID: id, Now: pgTimestamp(railsNow())})
	if err != nil {
		return fmt.Errorf("mark merchant unlinked: %w", err)
	}
	return nil
}

// Entry.mark_user_modified_for_transactions! and update_all(merchant_id:)
// on family.transactions.where(merchant_id: from).
func moveFamilyMerchantTransactions(ctx context.Context, q *store.Queries, current *Current, from string, to *string) error {
	err := q.MarkFamilyMerchantEntriesUserModified(ctx, store.MarkFamilyMerchantEntriesUserModifiedParams{FamilyID: current.Family.ID, MerchantID: from})
	if err != nil {
		return fmt.Errorf("mark entries user modified: %w", err)
	}
	err = q.ReassignFamilyMerchantTransactions(ctx, store.ReassignFamilyMerchantTransactionsParams{NewMerchantID: to, FamilyID: current.Family.ID, OldMerchantID: &from})
	if err != nil {
		return fmt.Errorf("reassign merchant: %w", err)
	}
	return nil
}

func (s *Server) mergeMerchants(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	count := 0
	err := s.inTx(ctx, func(q *store.Queries) error {
		target, sources, err := s.requestedMerchantMerge(ctx, q, paramsFrom(ctx), current)
		if err != nil {
			return err
		}
		for _, source := range sources {
			if err := moveFamilyMerchantTransactions(ctx, q, current, source.ID, &target.ID); err != nil {
				return err
			}
			if source.own() {
				if err := destroyFamilyMerchant(ctx, q, source.ID); err != nil {
					return err
				}
			}
		}
		count = len(sources)
		return nil
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": count})
}

// BaseController#requested_merge over the manageable merchants, without the
// target among the sources (Merchant::Merger).
func (s *Server) requestedMerchantMerge(ctx context.Context, q *store.Queries, params writeParams, current *Current) (merchantRecord, []merchantRecord, error) {
	targetID, err := params.text("target_id")
	if err != nil {
		return merchantRecord{}, nil, err
	}
	target, err := s.manageableMerchant(ctx, q, current, targetID)
	if errors.Is(err, errRecordNotFound) {
		return merchantRecord{}, nil, invalidParamError("target_id")
	}
	if err != nil {
		return merchantRecord{}, nil, err
	}
	ids, err := params.list("source_ids")
	if err != nil {
		return merchantRecord{}, nil, err
	}
	sources := []merchantRecord{}
	for _, id := range uniqueStrings(castUUIDs(ids)) {
		source, err := s.manageableMerchant(ctx, q, current, id)
		if errors.Is(err, errRecordNotFound) {
			continue
		}
		if err != nil {
			return merchantRecord{}, nil, err
		}
		sources = append(sources, source)
	}
	if len(ids) == 0 || slices.Contains(ids, target.ID) || len(sources) != len(ids) {
		return merchantRecord{}, nil, invalidParamError("source_ids")
	}
	return target, slices.DeleteFunc(sources, func(m merchantRecord) bool { return m.ID == target.ID }), nil
}

// manageableMerchant is MerchantsController#merchant: the family's own
// merchants and those on transactions the user can see.
func (s *Server) manageableMerchant(ctx context.Context, q *store.Queries, current *Current, rawID string) (merchantRecord, error) {
	id, ok := railsUUID(rawID)
	if !ok {
		return merchantRecord{}, errRecordNotFound
	}
	own, err := q.FamilyMerchantIDs(ctx, &current.Family.ID)
	if err != nil {
		return merchantRecord{}, fmt.Errorf("family merchants: %w", err)
	}
	assigned, err := q.AssignedMerchantIDs(ctx, store.AssignedMerchantIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		return merchantRecord{}, fmt.Errorf("assigned merchants: %w", err)
	}
	if !slices.Contains(own, id) && !slices.Contains(assigned, id) {
		return merchantRecord{}, errRecordNotFound
	}
	row, err := q.GetMerchant(ctx, id)
	if err != nil {
		return merchantRecord{}, notFoundAs(err, "find merchant")
	}
	return newMerchantRecord(row), nil
}
