package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const tagReservedName = "__untagged__"

type tagRecord struct {
	ID       string
	Name     *string
	Color    string
	FamilyID string
}

func (t tagRecord) json() tagJSON {
	return tagJSON{ID: t.ID, Name: t.Name, Color: t.Color}
}

func (s *Server) createTag(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	changes, err := req.params.nameAndColor(true)
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	created := tagRecord{Name: changes.name, Color: randomColor(), FamilyID: current.Family.ID}
	if changes.color != nil {
		created.Color = *changes.color
	}
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := validateTag(ctx, q, created, nil); err != nil {
			return err
		}
		id, err := q.InsertTag(ctx, store.InsertTagParams{Name: created.Name, Color: created.Color, FamilyID: created.FamilyID, Now: pgTimestamp(railsNow())})
		created.ID = id
		return err
	})
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created.json())
}

func (s *Server) updateTag(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	var updated tagRecord
	err := s.inTx(ctx, func(q *store.Queries) error {
		existing, err := findFamilyTag(ctx, q, current, r.PathValue("id"))
		if err != nil {
			return err
		}
		changes, err := req.params.nameAndColor(false)
		if err != nil {
			return err
		}
		updated = existing
		if changes.name != nil {
			updated.Name = changes.name
		}
		if changes.color != nil {
			updated.Color = *changes.color
		}
		if err := validateTag(ctx, q, updated, &existing); err != nil {
			return err
		}
		if sameString(updated.Name, existing.Name) && updated.Color == existing.Color {
			return nil
		}
		return q.UpdateTag(ctx, store.UpdateTagParams{ID: updated.ID, Name: updated.Name, Color: updated.Color, Now: pgTimestamp(railsNow())})
	})
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated.json())
}

// validateTag runs Tag's validations in their order.
func validateTag(ctx context.Context, q *store.Queries, t tagRecord, existing *tagRecord) error {
	messages := []string{}
	name := ""
	if t.Name != nil {
		name = *t.Name
	}
	if rubyBlank(name) {
		messages = append(messages, "Name can't be blank")
	}
	if existing == nil || !sameString(existing.Name, t.Name) {
		params := store.TagNameTakenParams{FamilyID: t.FamilyID, Name: &name}
		if existing != nil {
			params.ExceptID = &existing.ID
		}
		taken, err := q.TagNameTaken(ctx, params)
		if err != nil {
			return fmt.Errorf("tag name uniqueness: %w", err)
		}
		if taken {
			messages = append(messages, "Name has already been taken")
		}
	}
	if name == tagReservedName {
		messages = append(messages, "Name is reserved")
	}
	if !hexColorPattern.MatchString(t.Color) {
		messages = append(messages, "Color is invalid")
	}
	if len(messages) > 0 {
		return recordInvalid(messages)
	}
	return nil
}

func (s *Server) destroyTag(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	current := currentFrom(r.Context())
	if !requireMember(w, current) {
		return
	}
	ctx := r.Context()
	err := s.inTx(ctx, func(q *store.Queries) error {
		doomed, err := findFamilyTag(ctx, q, current, r.PathValue("id"))
		if err != nil {
			return err
		}
		replacement, err := replacementTag(ctx, q, req.params, current, doomed.ID)
		if err != nil {
			return err
		}
		return replaceAndDestroyTag(ctx, q, doomed.ID, replacement)
	})
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Tag#replace_and_destroy!: the taggings move to the replacement, except
// where it is already on the object; the rest go with the tag.
func replaceAndDestroyTag(ctx context.Context, q *store.Queries, id string, replacement *string) error {
	if replacement != nil {
		if err := q.MoveTaggings(ctx, store.MoveTaggingsParams{NewTagID: *replacement, OldTagID: id}); err != nil {
			return fmt.Errorf("move taggings: %w", err)
		}
	}
	if err := q.DeleteTaggingsOfTag(ctx, id); err != nil {
		return fmt.Errorf("delete taggings: %w", err)
	}
	if err := q.DeleteTag(ctx, id); err != nil {
		return fmt.Errorf("delete tag: %w", err)
	}
	return nil
}

// BaseController#replacement over the family's tags.
func replacementTag(ctx context.Context, q *store.Queries, params writeParams, current *Current, doomedID string) (*string, error) {
	if params.blank("replacement_id") {
		return nil, nil
	}
	id, ok := params.idLike("replacement_id")
	if !ok || id == doomedID {
		return nil, invalidParam("replacement_id")
	}
	row, err := q.GetFamilyTag(ctx, store.GetFamilyTagParams{FamilyID: current.Family.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidParam("replacement_id")
	}
	if err != nil {
		return nil, fmt.Errorf("find replacement tag: %w", err)
	}
	return &row.ID, nil
}

func findFamilyTag(ctx context.Context, q *store.Queries, current *Current, rawID string) (tagRecord, error) {
	id, ok := railsUUID(rawID)
	if !ok {
		return tagRecord{}, errRecordNotFound
	}
	row, err := q.GetFamilyTag(ctx, store.GetFamilyTagParams{FamilyID: current.Family.ID, ID: id})
	if err != nil {
		return tagRecord{}, notFoundAs(err, "find tag")
	}
	return tagRecord{ID: row.ID, Name: row.Name, Color: row.Color, FamilyID: current.Family.ID}, nil
}
