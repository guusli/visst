package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgRequireNonGuest  = "Guests cannot perform this action"
	msgCategoriesLocked = "Category creation is locked. Imports and bank syncs can still add categories."
)

var (
	errRecordNotFound = errors.New("record not found")
	hexColorPattern   = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	// Category::COLORS, Tag::COLORS and FamilyMerchant::COLORS are the same list.
	catalogColors = []string{"#e99537", "#4da568", "#6471eb", "#db5a54", "#df4e92", "#c44fe9", "#eb5429", "#61c9ea", "#805dee", "#6ad28a"}
)

// invalidParamError is Api::V1::BaseController::InvalidParam.
type invalidParamError string

func (e invalidParamError) Error() string { return fmt.Sprintf(msgInvalidParam, string(e)) }

// validationError is ActiveRecord::RecordInvalid: the record's full messages.
type validationError []string

func (e validationError) Error() string { return toSentence(e) }

// unprocessableError is a message Rails renders as it is with a 422.
type unprocessableError string

func (e unprocessableError) Error() string { return string(e) }

// writeCatalogError renders an error the way the controller's rescue_from
// handlers do. Every write runs in one transaction that is rolled back
// before this, so leaving the request to Rails is still possible.
func (s *Server) writeCatalogError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid invalidParamError
	var invalidRecord validationError
	var unprocessable unprocessableError
	switch {
	case errors.Is(err, errLeaveToRails):
		s.writeToRails(w, r)
	case errors.Is(err, errRecordNotFound):
		writeError(w, http.StatusNotFound, msgNotFound)
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, invalid.Error())
	case errors.As(err, &invalidRecord):
		writeError(w, http.StatusUnprocessableEntity, invalidRecord.Error())
	case errors.As(err, &unprocessable):
		writeError(w, http.StatusUnprocessableEntity, unprocessable.Error())
	default:
		internalError(w, r, err)
	}
}

// recordWriteRoute is writeRoute for /{id} paths. Rails reads a dot in the
// id as the start of a format (/tags/{id}.json), so those go to Rails.
func (s *Server) recordWriteRoute(next http.HandlerFunc) http.Handler {
	write := s.writeRoute(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.PathValue("id"), ".") {
			s.writeToRails(w, r)
			return
		}
		write.ServeHTTP(w, r)
	})
}

// requireMember is BaseController#require_member.
func requireMember(w http.ResponseWriter, current *Current) bool {
	if current.User.Role == "guest" {
		writeError(w, http.StatusForbidden, msgRequireNonGuest)
		return false
	}
	return true
}

func (s *Server) inTx(ctx context.Context, work func(q *store.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.Error("rollback", "err", err)
		}
	}()
	if err := work(s.queries.WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (p writeParams) has(name string) bool {
	_, ok := p[name]
	return ok
}

func (p writeParams) isNull(name string) bool {
	return strings.TrimSpace(string(p[name])) == "null"
}

// text is BaseController#text_param: the value if it is a string.
func (p writeParams) text(name string) (string, error) {
	raw, ok := p[name]
	var value string
	if !ok || !isJSONString(raw) || json.Unmarshal(raw, &value) != nil {
		return "", invalidParamError(name)
	}
	return value, nil
}

func isJSONString(raw json.RawMessage) bool {
	return strings.HasPrefix(strings.TrimSpace(string(raw)), `"`)
}

// blank is Object#blank? on a JSON param.
func (p writeParams) blank(name string) bool {
	raw, ok := p[name]
	if !ok {
		return true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return rubyBlank(v)
	case []any:
		return len(compactJSONArray(v)) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// idLike is a param Rails looks up with `.to_s`: only a string can name a
// record, anything else finds nothing.
func (p writeParams) idLike(name string) (string, bool) {
	value, err := p.text(name)
	if err != nil {
		return "", false
	}
	return railsUUID(value)
}

// list is BaseController#list_param without `allowed`, after Rails' deep
// munge has dropped the nulls from arrays.
func (p writeParams) list(name string) ([]string, error) {
	if p.blank(name) {
		return []string{}, nil
	}
	var values []any
	if err := json.Unmarshal(p[name], &values); err != nil {
		return nil, invalidParamError(name)
	}
	seen := map[string]bool{}
	list := []string{}
	for _, value := range compactJSONArray(values) {
		text, ok := value.(string)
		if !ok {
			return nil, invalidParamError(name)
		}
		if !seen[text] {
			seen[text] = true
			list = append(list, text)
		}
	}
	return list, nil
}

func compactJSONArray(values []any) []any {
	compact := []any{}
	for _, value := range values {
		if value != nil {
			compact = append(compact, value)
		}
	}
	return compact
}

// nameAndColor is BaseController#name_and_color.
type nameAndColor struct {
	name  *string
	color *string
}

func (p writeParams) nameAndColor(create bool) (nameAndColor, error) {
	changes := nameAndColor{}
	if p.has("name") || create {
		name, err := p.text("name")
		if err != nil {
			return changes, err
		}
		stripped := rubyStrip(name)
		changes.name = &stripped
	}
	if p.has("color") {
		color, err := p.text("color")
		if err != nil {
			return changes, err
		}
		changes.color = &color
	}
	return changes, nil
}

// castUUIDs is ActiveRecord's uuid cast of a list: values that are no uuid
// are dropped.
func castUUIDs(values []string) []string {
	ids := []string{}
	for _, value := range values {
		if id, ok := railsUUID(value); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func randomColor() string {
	return catalogColors[rand.IntN(len(catalogColors))]
}

// toSentence is Array#to_sentence in English.
func toSentence(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
}

func notFoundAs(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errRecordNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

func stringPtr(s string) *string { return &s }

func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
