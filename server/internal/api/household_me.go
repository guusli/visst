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

	"github.com/guusli/visst/server/internal/store"
)

// Period::PERIODS.keys
var periodKeys = []string{
	"last_day", "current_week", "last_7_days", "current_month", "last_month", "last_30_days",
	"last_90_days", "current_year", "last_365_days", "last_5_years", "last_10_years", "all_time",
}

var themes = []string{"light", "dark", "system"}

// URI::MailTo::EMAIL_REGEXP
var emailPattern = regexp.MustCompile(`^[a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

type meChanges struct {
	firstName, lastName *optionalText
	defaultPeriod       *string
	aiEnabled           *bool
	theme               *string
}

// optionalText is a value for a column that may become NULL.
type optionalText struct{ value *string }

// updateMe is MeController#update. A new email address is changed as
// User#initiate_email_change does on a self-hosted server that does not
// require confirmation; otherwise Rails sends the confirmation email.
func (s *Server) updateMe(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	params := req.params
	current := currentFrom(r.Context())
	changes, err := requestedMeChanges(params)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	newEmail, err := s.requestedEmailChange(r.Context(), current, params)
	if errors.Is(err, errLeaveToRails) {
		s.handWriteToRails(w, r)
		return
	}
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	hasPicture, err := s.queries.HasProfileImage(r.Context(), current.User.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if hasPicture {
		s.handWriteToRails(w, r)
		return
	}
	if changes.defaultPeriod != nil && !slices.Contains(periodKeys, *changes.defaultPeriod) {
		writeError(w, http.StatusUnprocessableEntity, "Default period is not included in the list")
		return
	}
	if err := s.saveMe(r.Context(), current.User, changes); err != nil {
		internalError(w, r, err)
		return
	}
	if newEmail != nil && s.writeFailed(w, r, s.changeEmail(r.Context(), current.User.ID, newEmail)) {
		return
	}
	s.renderMe(w, r)
}

// emailChange is a new address as the email column stores it, and the
// values the uniqueness validation looks for.
type emailChange struct {
	encrypted string
	lookups   []string
}

// requestedEmailChange is the email param when it differs from the saved
// address, nil when there is none. Rails takes the change when it would
// email a confirmation (errLeaveToRails), and when Go cannot downcase,
// encrypt or validate the user as Rails does.
func (s *Server) requestedEmailChange(ctx context.Context, current *Current, params writeParams) (*emailChange, error) {
	if !params.has("email") {
		return nil, nil
	}
	email, err := emailParam(params)
	if err != nil {
		return nil, err
	}
	if email == nil {
		return nil, errLeaveToRails
	}
	if *email == deref(current.User.Email) {
		return nil, nil
	}
	confirm, err := s.emailChangeNeedsConfirmation(ctx)
	if err != nil {
		return nil, err
	}
	_, savable, err := s.userSavableByGo(ctx, current)
	if err != nil {
		return nil, err
	}
	lookups, ok, err := s.invitationEmailValues(*email)
	if err != nil {
		return nil, err
	}
	if confirm || !savable || !ok {
		return nil, errLeaveToRails
	}
	return &emailChange{encrypted: lookups[0], lookups: lookups}, nil
}

// emailChangeNeedsConfirmation is the branch of User#initiate_email_change
// that sends EmailConfirmationMailer.
func (s *Server) emailChangeNeedsConfirmation(ctx context.Context) (bool, error) {
	if !s.config.SelfHosted {
		return true, nil
	}
	settings, err := s.loadRailsSettings(ctx)
	if err != nil {
		return false, err
	}
	return settings.boolean("require_email_confirmation", envFetch("REQUIRE_EMAIL_CONFIRMATION", "true") == "true"), nil
}

// changeEmail is update(email:) after the other changes were saved: a
// taken address fails it alone.
func (s *Server) changeEmail(ctx context.Context, userID string, change *emailChange) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		taken, err := q.EmailTakenByOther(ctx, store.EmailTakenByOtherParams{Emails: change.lookups, ID: userID})
		if err != nil {
			return fmt.Errorf("email uniqueness: %w", err)
		}
		if taken {
			return recordInvalid([]string{"Email has already been taken"})
		}
		params := store.UpdateUserEmailParams{ID: userID, Email: &change.encrypted, UpdatedAt: pgTimestamp(railsNow())}
		if err := q.UpdateUserEmail(ctx, params); err != nil {
			return fmt.Errorf("update email: %w", err)
		}
		return nil
	})
}

func requestedMeChanges(params writeParams) (meChanges, error) {
	var changes meChanges
	for _, field := range []struct {
		name   string
		target **optionalText
	}{{"first_name", &changes.firstName}, {"last_name", &changes.lastName}} {
		if !params.has(field.name) {
			continue
		}
		value, ok := params.stringValue(field.name)
		if !ok {
			return meChanges{}, paramError{name: field.name}
		}
		*field.target = &optionalText{value: normalizedName(value)}
	}
	if params.has("default_period") {
		value, ok := params.stringValue("default_period")
		if !ok {
			return meChanges{}, paramError{name: "default_period"}
		}
		changes.defaultPeriod = &value
	}
	if params.has("ai_enabled") {
		value, ok := params.boolValue("ai_enabled")
		if !ok {
			return meChanges{}, paramError{name: "ai_enabled"}
		}
		changes.aiEnabled = &value
	}
	if params.has("theme") {
		value, ok := params.stringValue("theme")
		if !ok || !slices.Contains(themes, value) {
			return meChanges{}, paramError{name: "theme"}
		}
		changes.theme = &value
	}
	return changes, nil
}

// normalizedName is User's `normalizes :first_name, :last_name`.
func normalizedName(value string) *string {
	stripped := rubyStrip(value)
	if rubyBlank(stripped) {
		return nil
	}
	return &stripped
}

// emailParam is MeController#email_param. Ruby lowercases outside ASCII in
// ways Go does not always match, so such an address is no answer (nil): Rails
// decides.
func emailParam(params writeParams) (*string, error) {
	value, ok := params.stringValue("email")
	if !ok {
		return nil, paramError{name: "email"}
	}
	stripped := rubyStrip(value)
	if !isASCII(stripped) {
		return nil, nil
	}
	email := strings.ToLower(stripped)
	if !emailPattern.MatchString(email) {
		return nil, paramError{name: "email"}
	}
	return &email, nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// saveMe is update!: only what differs from the saved value is written, and
// nothing at all when nothing does.
func (s *Server) saveMe(ctx context.Context, user store.GetSessionUserRow, changes meChanges) error {
	params := store.UpdateMeParams{ID: user.ID, UpdatedAt: pgTimestamp(time.Now())}
	changed := false
	if changes.firstName != nil && !equalText(changes.firstName.value, user.FirstName) {
		value, err := s.encryptOptional(changes.firstName.value)
		if err != nil {
			return err
		}
		params.SetFirstName, params.FirstName, changed = true, value, true
	}
	if changes.lastName != nil && !equalText(changes.lastName.value, user.LastName) {
		value, err := s.encryptOptional(changes.lastName.value)
		if err != nil {
			return err
		}
		params.SetLastName, params.LastName, changed = true, value, true
	}
	if changes.defaultPeriod != nil && *changes.defaultPeriod != user.DefaultPeriod {
		params.SetDefaultPeriod, params.DefaultPeriod, changed = true, *changes.defaultPeriod, true
	}
	if changes.aiEnabled != nil && *changes.aiEnabled != user.AiEnabled {
		params.SetAiEnabled, params.AiEnabled, changed = true, *changes.aiEnabled, true
	}
	if changes.theme != nil && !equalText(changes.theme, user.Theme) {
		params.SetTheme, params.Theme, changed = true, changes.theme, true
	}
	if !changed {
		return nil
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		if err := q.UpdateMe(ctx, params); err != nil {
			return fmt.Errorf("update user: %w", err)
		}
		return nil
	})
}

func equalText(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (s *Server) encryptOptional(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	encrypted, err := s.decryptor.Encrypt(*value, false)
	if err != nil {
		return nil, fmt.Errorf("encrypt: %w", err)
	}
	return &encrypted, nil
}

// renderMe answers with me_json for the user as saved now.
func (s *Server) renderMe(w http.ResponseWriter, r *http.Request) {
	current, err := s.loadCurrent(r)
	if err != nil {
		internalError(w, r, err)
		return
	}
	s.getMe(w, r.WithContext(context.WithValue(r.Context(), currentKey{}, current)))
}
