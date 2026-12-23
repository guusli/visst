package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const (
	categoryReservedName = "__uncategorized__"
	msgCategoryLevels    = "Parent can't have more than 2 levels of subcategories"
	msgMergeIntoChild    = "A parent category cannot be merged into its own subcategory"
	msgMergeWithChildren = "Cannot merge a category with subcategories into a subcategory"
)

type categoryRecord struct {
	ID       string
	Name     string
	Color    string
	Icon     string
	ParentID *string
	FamilyID string
}

func (c categoryRecord) json() categoryJSON {
	return categoryJSON{ID: c.ID, Name: c.Name, Color: c.Color, ParentID: c.ParentID, Icon: c.Icon}
}

type categoryChanges struct {
	nameAndColor
	icon      *string
	parentSet bool
	parentID  *string
}

func (s *Server) createCategory(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) || !s.requireUnlocked(w, r, current) {
		return
	}
	created, err := s.insertRequestedCategory(r.Context(), current, paramsFrom(r.Context()))
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created.json())
}

func (s *Server) insertRequestedCategory(ctx context.Context, current *Current, params writeParams) (categoryRecord, error) {
	changes, err := s.categoryChanges(ctx, params, current, "", true)
	if err != nil {
		return categoryRecord{}, err
	}
	created := categoryRecord{Name: *changes.name, Color: randomColor(), FamilyID: current.Family.ID, ParentID: changes.parentID}
	if changes.color != nil {
		created.Color = *changes.color
	}
	created.Icon = suggestedCategoryIcon(created.Name)
	if changes.icon != nil {
		created.Icon = *changes.icon
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := validateCategory(ctx, q, created, nil); err != nil {
			return err
		}
		if err := inheritParentColor(ctx, q, &created); err != nil {
			return err
		}
		id, err := q.InsertCategory(ctx, store.InsertCategoryParams{
			Name: created.Name, Color: created.Color, LucideIcon: created.Icon, ParentID: created.ParentID,
			FamilyID: created.FamilyID, Now: pgTimestamp(railsNow()),
		})
		created.ID = id
		return err
	})
	return created, err
}

func (s *Server) updateCategory(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	var updated categoryRecord
	err := s.inTx(ctx, func(q *store.Queries) error {
		existing, err := findFamilyCategory(ctx, q, current, r.PathValue("id"))
		if err != nil {
			return err
		}
		changes, err := s.categoryChanges(ctx, paramsFrom(ctx), current, r.PathValue("id"), false)
		if err != nil {
			return err
		}
		if changes.parentID != nil && *changes.parentID == existing.ID {
			return errLeaveToRails
		}
		updated, err = saveCategory(ctx, q, existing, changes)
		return err
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.json())
}

// saveCategory is category.update!(changes) with Category's validations
// and callbacks.
func saveCategory(ctx context.Context, q *store.Queries, existing categoryRecord, changes categoryChanges) (categoryRecord, error) {
	updated := existing
	if changes.name != nil {
		updated.Name = *changes.name
	}
	if changes.color != nil {
		updated.Color = *changes.color
	}
	if changes.icon != nil {
		updated.Icon = *changes.icon
	}
	if changes.parentSet {
		updated.ParentID = changes.parentID
	}
	if err := validateCategory(ctx, q, updated, &existing); err != nil {
		return updated, err
	}
	if err := inheritParentColor(ctx, q, &updated); err != nil {
		return updated, err
	}
	if updated == existing || sameCategory(updated, existing) {
		return updated, nil
	}
	now := pgTimestamp(railsNow())
	err := q.UpdateCategory(ctx, store.UpdateCategoryParams{
		ID: updated.ID, Name: updated.Name, Color: updated.Color, LucideIcon: updated.Icon, ParentID: updated.ParentID, Now: now,
	})
	if err != nil {
		return updated, fmt.Errorf("update category: %w", err)
	}
	if updated.Color != existing.Color {
		if err := q.PropagateCategoryColor(ctx, store.PropagateCategoryColorParams{Color: updated.Color, Now: now, ParentID: &updated.ID}); err != nil {
			return updated, fmt.Errorf("propagate category color: %w", err)
		}
	}
	return updated, nil
}

func sameCategory(a, b categoryRecord) bool {
	return a.Name == b.Name && a.Color == b.Color && a.Icon == b.Icon && sameString(a.ParentID, b.ParentID)
}

// validateCategory runs Category's validations in their order. existing is
// the saved record for an update, nil for a new one.
func validateCategory(ctx context.Context, q *store.Queries, c categoryRecord, existing *categoryRecord) error {
	messages := []string{}
	if rubyBlank(c.Name) {
		messages = append(messages, "Name can't be blank")
	}
	if rubyBlank(c.Color) {
		messages = append(messages, "Color can't be blank")
	}
	if rubyBlank(c.Icon) {
		messages = append(messages, "Lucide icon can't be blank")
	}
	if !hexColorPattern.MatchString(c.Color) {
		messages = append(messages, "Color is invalid")
	}
	if existing == nil || existing.Name != c.Name {
		params := store.CategoryNameTakenParams{FamilyID: c.FamilyID, Name: c.Name}
		if existing != nil {
			params.ExceptID = &existing.ID
		}
		taken, err := q.CategoryNameTaken(ctx, params)
		if err != nil {
			return fmt.Errorf("category name uniqueness: %w", err)
		}
		if taken {
			messages = append(messages, "Name has already been taken")
		}
	}
	if c.Name == categoryReservedName {
		messages = append(messages, "Name is reserved")
	}
	tooDeep, err := categoryTooDeep(ctx, q, c, existing != nil)
	if err != nil {
		return err
	}
	if tooDeep {
		messages = append(messages, msgCategoryLevels)
	}
	if len(messages) > 0 {
		return validationError(messages)
	}
	return nil
}

// Category#category_level_limit
func categoryTooDeep(ctx context.Context, q *store.Queries, c categoryRecord, persisted bool) (bool, error) {
	parent, err := categoryParent(ctx, q, c)
	if err != nil || parent == nil {
		return false, err
	}
	parentIsSubcategory := false
	if parent.ParentID != nil {
		if parentIsSubcategory, err = q.CategoryExists(ctx, *parent.ParentID); err != nil {
			return false, fmt.Errorf("category grandparent: %w", err)
		}
	}
	if parentIsSubcategory || !persisted {
		return parentIsSubcategory, nil
	}
	hasSubcategories, err := q.CategoryHasSubcategories(ctx, &c.ID)
	if err != nil {
		return false, fmt.Errorf("category subcategories: %w", err)
	}
	return hasSubcategories, nil
}

// categoryParent is the parent when Category#subcategory? holds.
func categoryParent(ctx context.Context, q *store.Queries, c categoryRecord) (*store.GetCategoryByIDRow, error) {
	if c.ParentID == nil {
		return nil, nil
	}
	parent, err := q.GetCategoryByID(ctx, *c.ParentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("category parent: %w", err)
	}
	return &parent, nil
}

// Category#inherit_color_from_parent
func inheritParentColor(ctx context.Context, q *store.Queries, c *categoryRecord) error {
	parent, err := categoryParent(ctx, q, *c)
	if err != nil || parent == nil {
		return err
	}
	c.Color = parent.Color
	return nil
}

// categoryChanges is CategoriesController#requested_changes.
func (s *Server) categoryChanges(ctx context.Context, params writeParams, current *Current, pathID string, create bool) (categoryChanges, error) {
	base, err := params.nameAndColor(create)
	if err != nil {
		return categoryChanges{}, err
	}
	changes := categoryChanges{nameAndColor: base}
	if params.has("icon") {
		icon, err := params.text("icon")
		if err != nil || !slices.Contains(categoryIconCodes, icon) {
			return changes, invalidParamError("icon")
		}
		changes.icon = &icon
	}
	if params.has("parent_id") {
		changes.parentSet = true
		changes.parentID, err = s.requestedParent(ctx, params, current, pathID)
	}
	return changes, err
}

func (s *Server) requestedParent(ctx context.Context, params writeParams, current *Current, pathID string) (*string, error) {
	if params.isNull("parent_id") {
		return nil, nil
	}
	if raw, err := params.text("parent_id"); err == nil && raw == pathID {
		return nil, invalidParamError("parent_id")
	}
	id, ok := params.idLike("parent_id")
	if !ok {
		return nil, invalidParamError("parent_id")
	}
	parent, err := s.queries.GetFamilyCategory(ctx, store.GetFamilyCategoryParams{FamilyID: current.Family.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidParamError("parent_id")
	}
	if err != nil {
		return nil, fmt.Errorf("find parent category: %w", err)
	}
	return &parent.ID, nil
}

func findFamilyCategory(ctx context.Context, q *store.Queries, current *Current, rawID string) (categoryRecord, error) {
	id, ok := railsUUID(rawID)
	if !ok {
		return categoryRecord{}, errRecordNotFound
	}
	row, err := q.GetFamilyCategory(ctx, store.GetFamilyCategoryParams{FamilyID: current.Family.ID, ID: id})
	if err != nil {
		return categoryRecord{}, notFoundAs(err, "find category")
	}
	return categoryRecord{ID: row.ID, Name: row.Name, Color: row.Color, Icon: row.LucideIcon, ParentID: row.ParentID, FamilyID: row.FamilyID}, nil
}

// requireUnlocked is CategoriesController#require_unlocked.
func (s *Server) requireUnlocked(w http.ResponseWriter, r *http.Request, current *Current) bool {
	family, err := s.queries.GetFamilySettings(r.Context(), current.Family.ID)
	if err != nil {
		internalError(w, r, fmt.Errorf("load family: %w", err))
		return false
	}
	if family.CategoriesLocked {
		writeError(w, http.StatusUnprocessableEntity, msgCategoriesLocked)
		return false
	}
	return true
}

func (s *Server) destroyCategory(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	err := s.inTx(ctx, func(q *store.Queries) error {
		doomed, err := findFamilyCategory(ctx, q, current, r.PathValue("id"))
		if err != nil {
			return err
		}
		replacement, err := s.replacementCategory(ctx, q, paramsFrom(ctx), current, doomed.ID)
		if err != nil {
			return err
		}
		if _, err := reassignCategory(ctx, q, doomed.ID, replacement); err != nil {
			return err
		}
		return destroyCategoryRecord(ctx, q, doomed.ID)
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// BaseController#replacement over the family's categories.
func (s *Server) replacementCategory(ctx context.Context, q *store.Queries, params writeParams, current *Current, doomedID string) (*string, error) {
	if params.blank("replacement_id") {
		return nil, nil
	}
	id, ok := params.idLike("replacement_id")
	if !ok || id == doomedID {
		return nil, invalidParamError("replacement_id")
	}
	row, err := q.GetFamilyCategory(ctx, store.GetFamilyCategoryParams{FamilyID: current.Family.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidParamError("replacement_id")
	}
	if err != nil {
		return nil, fmt.Errorf("find replacement category: %w", err)
	}
	return &row.ID, nil
}

// destroyCategoryRecord is Category#destroy!: its callbacks, the dependent
// nullifies, then the row. budget_categories would stop it with a foreign
// key error, which is left to Rails.
func destroyCategoryRecord(ctx context.Context, q *store.Queries, id string) error {
	budgeted, err := q.CategoryHasBudgetCategories(ctx, id)
	if err != nil {
		return fmt.Errorf("category budgets: %w", err)
	}
	if budgeted {
		return errLeaveToRails
	}
	if _, err := reassignCategory(ctx, q, id, nil); err != nil {
		return err
	}
	if err := q.NullifySubcategories(ctx, &id); err != nil {
		return fmt.Errorf("nullify subcategories: %w", err)
	}
	if err := q.DeleteCategory(ctx, id); err != nil {
		return fmt.Errorf("delete category: %w", err)
	}
	return nil
}

// reassignCategory is Transaction.reassign_category!(category.transactions, to).
func reassignCategory(ctx context.Context, q *store.Queries, from string, to *string) (int, error) {
	ids, err := q.ReassignCategoryTransactions(ctx, store.ReassignCategoryTransactionsParams{NewCategoryID: to, OldCategoryID: &from})
	if err != nil {
		return 0, fmt.Errorf("reassign category: %w", err)
	}
	return len(ids), afterCategoryReassign(ctx, q, ids)
}

// The rest of Transaction.reassign_category!: end the automatic claims and
// touch the entries of the reassigned transactions.
func afterCategoryReassign(ctx context.Context, q *store.Queries, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := q.SupersedeCategoryClaims(ctx, ids); err != nil {
		return fmt.Errorf("supersede category claims: %w", err)
	}
	if err := q.TouchTransactionEntries(ctx, store.TouchTransactionEntriesParams{Now: pgTimestamp(railsNow()), Ids: ids}); err != nil {
		return fmt.Errorf("touch entries: %w", err)
	}
	return nil
}

func (s *Server) mergeCategories(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	count := 0
	err := s.inTx(ctx, func(q *store.Queries) error {
		target, sources, err := requestedCategoryMerge(ctx, q, paramsFrom(ctx), current)
		if err != nil {
			return err
		}
		if err := validateCategoryMerge(ctx, q, current, target, sources); err != nil {
			return err
		}
		count, err = mergeCategorySources(ctx, q, current, target, sources)
		return err
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": count})
}

// BaseController#requested_merge over the family's categories.
func requestedCategoryMerge(ctx context.Context, q *store.Queries, params writeParams, current *Current) (categoryRecord, []categoryRecord, error) {
	targetID, err := params.text("target_id")
	if err != nil {
		return categoryRecord{}, nil, err
	}
	target, err := findFamilyCategory(ctx, q, current, targetID)
	if errors.Is(err, errRecordNotFound) {
		return categoryRecord{}, nil, invalidParamError("target_id")
	}
	if err != nil {
		return categoryRecord{}, nil, err
	}
	ids, err := params.list("source_ids")
	if err != nil {
		return categoryRecord{}, nil, err
	}
	sources := []categoryRecord{}
	for _, id := range uniqueStrings(castUUIDs(ids)) {
		source, err := findFamilyCategory(ctx, q, current, id)
		if errors.Is(err, errRecordNotFound) {
			continue
		}
		if err != nil {
			return categoryRecord{}, nil, err
		}
		sources = append(sources, source)
	}
	if len(ids) == 0 || slices.Contains(ids, target.ID) || len(sources) != len(ids) {
		return categoryRecord{}, nil, invalidParamError("source_ids")
	}
	return target, slices.DeleteFunc(sources, func(c categoryRecord) bool { return c.ID == target.ID }), nil
}

// Category::Merger's validate_hierarchy! and validate_reparenting!.
func validateCategoryMerge(ctx context.Context, q *store.Queries, current *Current, target categoryRecord, sources []categoryRecord) error {
	ancestors, err := categoryAncestorIDs(ctx, q, current, target)
	if err != nil {
		return err
	}
	for _, source := range sources {
		if slices.Contains(ancestors, source.ID) {
			return unprocessableError(msgMergeIntoChild)
		}
	}
	if target.ParentID == nil {
		return nil
	}
	for _, source := range sources {
		parent := source.ID
		has, err := q.FamilyCategoryHasSubcategories(ctx, store.FamilyCategoryHasSubcategoriesParams{FamilyID: current.Family.ID, ParentID: &parent})
		if err != nil {
			return fmt.Errorf("source subcategories: %w", err)
		}
		if has {
			return unprocessableError(msgMergeWithChildren)
		}
	}
	return nil
}

func categoryAncestorIDs(ctx context.Context, q *store.Queries, current *Current, c categoryRecord) ([]string, error) {
	ids := []string{}
	next := c.ParentID
	for next != nil && !slices.Contains(ids, *next) {
		ids = append(ids, *next)
		parent, err := findFamilyCategory(ctx, q, current, *next)
		if errors.Is(err, errRecordNotFound) {
			break
		}
		if err != nil {
			return nil, err
		}
		next = parent.ParentID
	}
	return ids, nil
}

// Category::Merger#merge_sources!
func mergeCategorySources(ctx context.Context, q *store.Queries, current *Current, target categoryRecord, sources []categoryRecord) (int, error) {
	for _, source := range sources {
		ids, err := q.ReassignFamilyCategoryTransactions(ctx, store.ReassignFamilyCategoryTransactionsParams{
			NewCategoryID: &target.ID, FamilyID: current.Family.ID, OldCategoryID: &source.ID,
		})
		if err != nil {
			return 0, fmt.Errorf("reassign merged category: %w", err)
		}
		if err := afterCategoryReassign(ctx, q, ids); err != nil {
			return 0, err
		}
		err = q.ReparentFamilySubcategories(ctx, store.ReparentFamilySubcategoriesParams{
			NewParentID: &target.ID, FamilyID: current.Family.ID, OldParentID: &source.ID,
		})
		if err != nil {
			return 0, fmt.Errorf("reparent subcategories: %w", err)
		}
		if err := destroyCategoryRecord(ctx, q, source.ID); err != nil {
			return 0, err
		}
	}
	return len(sources), nil
}

// createDefaultCategories is Category.bootstrap! on the family's categories,
// then the index.
func (s *Server) createDefaultCategories(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) || !s.requireUnlocked(w, r, current) {
		return
	}
	ctx := r.Context()
	err := s.inTx(ctx, func(q *store.Queries) error {
		for _, defaults := range defaultCategories {
			if err := findOrCreateCategory(ctx, q, current, defaults); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.writeCatalogError(w, r, err)
		return
	}
	s.listCategories(w, r)
}

func findOrCreateCategory(ctx context.Context, q *store.Queries, current *Current, defaults categoryRecord) error {
	_, err := q.FindFamilyCategoryByName(ctx, store.FindFamilyCategoryByNameParams{FamilyID: current.Family.ID, Name: defaults.Name})
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("find default category: %w", err)
	}
	defaults.FamilyID = current.Family.ID
	if err := validateCategory(ctx, q, defaults, nil); err != nil {
		return err
	}
	_, err = q.InsertCategory(ctx, store.InsertCategoryParams{
		Name: defaults.Name, Color: defaults.Color, LucideIcon: defaults.Icon, FamilyID: defaults.FamilyID, Now: pgTimestamp(railsNow()),
	})
	if err != nil {
		return fmt.Errorf("create default category: %w", err)
	}
	return nil
}

// railsNow is Time.current as Rails stores it, to the microsecond.
func railsNow() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// Category.suggested_icon
func suggestedCategoryIcon(name string) string {
	lower := strings.ToLower(name)
	for _, keyword := range categoryIconKeywords {
		if keyword.pattern.MatchString(lower) {
			return keyword.icon
		}
	}
	return "shapes"
}

type categoryIconKeyword struct {
	pattern *regexp.Regexp
	icon    string
}
