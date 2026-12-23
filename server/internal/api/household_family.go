package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

const (
	msgRequireNonGuest       = "Guests cannot perform this action"
	msgCannotRemoveSelf      = "You cannot remove yourself from the account."
	msgMemberOwnsOtherFamily = "This member still owns accounts in another household and cannot be removed. Transfer or remove those accounts first."
	msgLastSuperAdmin        = "Cannot remove the last active super admin. Promote another user to super admin first."
	msgInvitationNotSent     = "Could not send invitation"
	invitationLifetimeInDays = 3
	pgForeignKeyViolation    = "23503"
	pgUniqueViolation        = "23505"
)

// Family::DATE_FORMATS, MONIKERS and SHARING_DEFAULTS.
var (
	familyDateFormats     = []string{"%m-%d-%Y", "%d.%m.%Y", "%d-%m-%Y", "%Y-%m-%d", "%d/%m/%Y", "%Y/%m/%d", "%m/%d/%Y", "%e/%m/%Y", "%Y.%m.%d", "%Y%m%d", "%d %b %Y"}
	familyMonikers        = []string{"Family", "Group"}
	familySharingDefaults = []string{"shared", "private"}
	invitationRoles       = []string{"admin", "member", "guest"}
)

type familyChanges struct {
	name                         *string
	defaultAccountSharing        *string
	timezone                     *optionalText
	autoGenerateTransactionNames *bool
	monthStartDay                *int32
	country                      *string
}

// updateFamily is FamilyController#update. Rails answers when the result
// needs it: a time zone outside the usual list, a currency Family would
// normalize, members with profile pictures.
func (s *Server) updateFamily(w http.ResponseWriter, r *http.Request, params writeParams) {
	current := currentFrom(r.Context())
	if current.User.Role == "guest" {
		writeError(w, http.StatusForbidden, msgRequireNonGuest)
		return
	}
	adminFields := []string{"name", "default_account_sharing", "auto_generate_transaction_names"}
	if slices.ContainsFunc(adminFields, params.has) && !isAdmin(current.User.Role) {
		writeError(w, http.StatusForbidden, msgRequireAdmin)
		return
	}
	changes, err := requestedFamilyChanges(params)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	ctx := r.Context()
	family, err := s.queries.GetFamilyForUpdate(ctx, current.Family.ID)
	if err != nil {
		internalError(w, r, fmt.Errorf("load family: %w", err))
		return
	}
	timezone := family.Timezone
	if changes.timezone != nil {
		timezone = changes.timezone.value
	}
	leave, err := s.familyWriteNeedsRails(ctx, family, timezone)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if leave {
		s.handWriteToRails(w, r)
		return
	}
	if messages := familyValidationErrors(family, changes); len(messages) > 0 {
		writeError(w, http.StatusUnprocessableEntity, toSentence(messages))
		return
	}
	if err := s.saveFamily(ctx, family, changes); err != nil {
		internalError(w, r, err)
		return
	}
	s.getFamily(w, r)
}

func requestedFamilyChanges(params writeParams) (familyChanges, error) {
	var changes familyChanges
	for _, field := range []string{"name", "default_account_sharing", "timezone"} {
		if !params.has(field) {
			continue
		}
		value, ok := params.text(field)
		if !ok {
			return familyChanges{}, paramError{name: field}
		}
		switch field {
		case "name":
			changes.name = &value
		case "default_account_sharing":
			changes.defaultAccountSharing = &value
		case "timezone":
			changes.timezone = &optionalText{value: normalizedTimezone(value)}
		}
	}
	if params.has("auto_generate_transaction_names") {
		value, ok := params.boolean("auto_generate_transaction_names")
		if !ok {
			return familyChanges{}, paramError{name: "auto_generate_transaction_names"}
		}
		changes.autoGenerateTransactionNames = &value
	}
	if params.has("month_start_day") {
		day, ok := monthStartDayParam(params)
		if !ok {
			return familyChanges{}, paramError{name: "month_start_day"}
		}
		changes.monthStartDay = &day
	}
	if params.has("country") {
		value, ok := params.text("country")
		if !ok || !slices.ContainsFunc(countryOptions, func(o option) bool { return o.value == value }) {
			return familyChanges{}, paramError{name: "country"}
		}
		changes.country = &value
	}
	return changes, nil
}

// monthStartDayParam is `params[:month_start_day].in?(1..28)`, which a Float
// passes too; the integer column then keeps its whole part.
func monthStartDayParam(params writeParams) (int32, bool) {
	number, ok := params.number("month_start_day")
	if !ok {
		return 0, false
	}
	value, err := strconv.ParseFloat(string(number), 64)
	if err != nil || value < 1 || value > 28 {
		return 0, false
	}
	return int32(math.Trunc(value)), true
}

// normalizedTimezone is Family's `normalizes :timezone`.
func normalizedTimezone(value string) *string {
	stripped := rubyStrip(value)
	if mapped, ok := railsTimeZones[stripped]; ok {
		return &mapped
	}
	if rubyBlank(stripped) {
		return nil
	}
	return &stripped
}

// familyWriteNeedsRails says whether Rails has to answer: Go knows only the
// listed zones to be valid, does not normalize currencies, and the response
// is Rails' for members with pictures or when SMTP decides on emails.
func (s *Server) familyWriteNeedsRails(ctx context.Context, family store.GetFamilyForUpdateRow, timezone *string) (bool, error) {
	if !timezoneListed(timezone) || s.smtpNeedsChecking() || family.EnabledCurrencies != nil {
		return true, nil
	}
	if family.Currency != nil {
		if _, known := currencySymbols[*family.Currency]; !known {
			return true, nil
		}
	}
	rows, err := s.queries.ListActiveMembers(ctx, family.ID)
	if err != nil {
		return false, fmt.Errorf("load members: %w", err)
	}
	return slices.ContainsFunc(rows, func(row store.ListActiveMembersRow) bool { return row.HasPicture }), nil
}

// familyValidationErrors are Family's validations that the change can fail,
// in the order Rails runs them.
func familyValidationErrors(family store.GetFamilyForUpdateRow, changes familyChanges) []string {
	monthStartDay := family.MonthStartDay
	if changes.monthStartDay != nil {
		monthStartDay = *changes.monthStartDay
	}
	sharing := family.DefaultAccountSharing
	if changes.defaultAccountSharing != nil {
		sharing = *changes.defaultAccountSharing
	}
	var messages []string
	if family.DateFormat == nil || !slices.Contains(familyDateFormats, *family.DateFormat) {
		messages = append(messages, "Date format is not included in the list")
	}
	if monthStartDay < 1 || monthStartDay > 28 {
		messages = append(messages, "Month start day is not included in the list")
	}
	if !slices.Contains(familyMonikers, family.Moniker) {
		messages = append(messages, "Moniker is not included in the list")
	}
	if !slices.Contains(familySharingDefaults, sharing) {
		messages = append(messages, "Default account sharing is not included in the list")
	}
	return messages
}

func (s *Server) saveFamily(ctx context.Context, family store.GetFamilyForUpdateRow, changes familyChanges) error {
	params := store.UpdateFamilySettingsParams{ID: family.ID, UpdatedAt: pgTimestamp(time.Now())}
	changed := false
	if changes.name != nil && !equalText(changes.name, family.Name) {
		params.SetName, params.Name, changed = true, changes.name, true
	}
	if changes.defaultAccountSharing != nil && *changes.defaultAccountSharing != family.DefaultAccountSharing {
		params.SetDefaultAccountSharing, params.DefaultAccountSharing, changed = true, *changes.defaultAccountSharing, true
	}
	if changes.timezone != nil && !equalText(changes.timezone.value, family.Timezone) {
		params.SetTimezone, params.Timezone, changed = true, changes.timezone.value, true
	}
	if changes.autoGenerateTransactionNames != nil && *changes.autoGenerateTransactionNames != family.AutoGenerateTransactionNames {
		params.SetAutoGenerateTransactionNames, params.AutoGenerateTransactionNames, changed = true, *changes.autoGenerateTransactionNames, true
	}
	if changes.monthStartDay != nil && *changes.monthStartDay != family.MonthStartDay {
		params.SetMonthStartDay, params.MonthStartDay, changed = true, *changes.monthStartDay, true
	}
	if changes.country != nil && !equalText(changes.country, family.Country) {
		params.SetCountry, params.Country, changed = true, changes.country, true
	}
	if !changed {
		return nil
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		if err := q.UpdateFamilySettings(ctx, params); err != nil {
			return fmt.Errorf("update family: %w", err)
		}
		return nil
	})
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

// requireAdmin is BaseController#require_admin.
func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if isAdmin(currentFrom(r.Context()).User.Role) {
		return true
	}
	writeError(w, http.StatusForbidden, msgRequireAdmin)
	return false
}

// pathID reads an id the way Rails routes and Active Record's uuid type do:
// a dot starts a format, so such a request is Rails'; anything that is no
// uuid finds nothing.
func pathID(r *http.Request) (id string, found bool, leaveToRails bool) {
	raw := r.PathValue("id")
	if strings.Contains(raw, ".") {
		return "", false, true
	}
	id, ok := railsUUID(raw)
	return id, ok, false
}

// destroyMember is FamilyController#destroy_member with User#purge.
func (s *Server) destroyMember(w http.ResponseWriter, r *http.Request, _ writeParams) {
	if !requireAdmin(w, r) {
		return
	}
	current := currentFrom(r.Context())
	ctx := r.Context()
	id, found, leave := pathID(r)
	if leave {
		s.handWriteToRails(w, r)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	member, err := s.queries.FindFamilyUser(ctx, store.FindFamilyUserParams{FamilyID: current.Family.ID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if err != nil {
		internalError(w, r, fmt.Errorf("load member: %w", err))
		return
	}
	if member.ID == current.User.ID {
		writeError(w, http.StatusUnprocessableEntity, msgCannotRemoveSelf)
		return
	}
	ownsElsewhere, err := s.queries.OwnsAccountsOutsideFamily(ctx, store.OwnsAccountsOutsideFamilyParams{UserID: &member.ID, FamilyID: current.Family.ID})
	if err != nil {
		internalError(w, r, fmt.Errorf("check owned accounts: %w", err))
		return
	}
	if ownsElsewhere {
		writeError(w, http.StatusUnprocessableEntity, msgMemberOwnsOtherFamily)
		return
	}
	emails, ok, err := s.memberInvitationEmails(member)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if member.HasPicture || !ok {
		s.handWriteToRails(w, r)
		return
	}
	err = s.purgeMember(ctx, current.Family.ID, member)
	if errors.Is(err, errLastSuperAdmin) {
		writeError(w, http.StatusUnprocessableEntity, msgLastSuperAdmin)
		return
	}
	if isPgError(err, pgForeignKeyViolation) {
		s.handWriteToRails(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.deleteInvitationFor(ctx, current.Family.ID, emails); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// memberInvitationEmails are the values find_by(email:) looks for: the
// member's email, downcased, encrypted and plain. Not ok when Go cannot
// downcase or encrypt it as Rails does.
func (s *Server) memberInvitationEmails(member store.FindFamilyUserRow) ([]string, bool, error) {
	if err := s.decryptInPlace(&member.Email); err != nil {
		return nil, false, fmt.Errorf("decrypt member email: %w", err)
	}
	if member.Email == nil {
		return nil, true, nil
	}
	return s.invitationEmailValues(*member.Email)
}

func (s *Server) invitationEmailValues(email string) ([]string, bool, error) {
	if !isASCII(email) {
		return nil, false, nil
	}
	email = strings.ToLower(email)
	encrypted, err := s.decryptor.Encrypt(email, true)
	if errors.Is(err, railscompat.ErrCompressedDeterministic) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("encrypt email: %w", err)
	}
	return []string{encrypted, email}, true, nil
}

var errLastSuperAdmin = errors.New("last super admin")

// purgeMember is User#purge for a family that keeps other users: the
// member's accounts go to another user, then the member is destroyed with
// its dependents.
func (s *Server) purgeMember(ctx context.Context, familyID string, member store.FindFamilyUserRow) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		if err := reassignOwnedAccounts(ctx, q, familyID, member.ID); err != nil {
			return err
		}
		if member.Role == "super_admin" && member.Active {
			ids, err := q.LockActiveSuperAdminIDs(ctx)
			if err != nil {
				return fmt.Errorf("lock super admins: %w", err)
			}
			if len(ids) <= 1 && slices.Contains(ids, member.ID) {
				return errLastSuperAdmin
			}
		}
		for _, step := range []struct {
			name string
			run  func(context.Context, string) error
		}{
			{"sessions", q.DeleteUserSessions},
			{"passkeys", q.DeleteUserWebauthnCredentials},
			{"invitations", q.DeleteInvitationsByInviter},
			{"account shares", q.DeleteUserAccountShares},
			{"user", q.DeleteUser},
		} {
			if err := step.run(ctx, member.ID); err != nil {
				return fmt.Errorf("delete %s: %w", step.name, err)
			}
		}
		return nil
	})
}

// reassignOwnedAccounts is User#reassign_owned_accounts!.
func reassignOwnedAccounts(ctx context.Context, q *store.Queries, familyID, userID string) error {
	accountIDs, err := q.OwnedAccountIDs(ctx, &userID)
	if err != nil {
		return fmt.Errorf("owned accounts: %w", err)
	}
	if len(accountIDs) == 0 {
		return nil
	}
	others := store.FamilyAdminOtherThanParams{FamilyID: familyID, UserID: userID}
	newOwner, err := q.FamilyAdminOtherThan(ctx, others)
	if errors.Is(err, pgx.ErrNoRows) {
		newOwner, err = q.OldestFamilyUserOtherThan(ctx, store.OldestFamilyUserOtherThanParams(others))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("new owner: %w", err)
	}
	if err := q.ReassignAccounts(ctx, store.ReassignAccountsParams{OwnerID: &newOwner, Ids: accountIDs}); err != nil {
		return fmt.Errorf("reassign accounts: %w", err)
	}
	if err := q.DeleteAccountSharesOf(ctx, store.DeleteAccountSharesOfParams{AccountIds: accountIDs, UserID: newOwner}); err != nil {
		return fmt.Errorf("delete new owner's shares: %w", err)
	}
	return nil
}

func (s *Server) deleteInvitationFor(ctx context.Context, familyID string, emails []string) error {
	if emails == nil {
		return nil
	}
	id, err := s.queries.FindFamilyInvitationByEmail(ctx, store.FindFamilyInvitationByEmailParams{FamilyID: familyID, Emails: emails})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find member's invitation: %w", err)
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		if err := q.DeleteInvitation(ctx, id); err != nil {
			return fmt.Errorf("delete member's invitation: %w", err)
		}
		return nil
	})
}

func isPgError(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

type newInvitation struct {
	email, role string
	// emailValues are the encrypted and plain email, for lookups.
	emailValues []string
}

// createInvitation is FamilyController#create_invitation. When invitations
// are emailed, Rails sends it.
func (s *Server) createInvitation(w http.ResponseWriter, r *http.Request, params writeParams) {
	if !requireAdmin(w, r) {
		return
	}
	if !s.config.SelfHosted || s.smtpNeedsChecking() {
		s.handWriteToRails(w, r)
		return
	}
	email, ok := params.text("email")
	if !ok {
		writeInvalidParam(w, "email")
		return
	}
	role, ok := params.text("role")
	if !ok {
		writeInvalidParam(w, "role")
		return
	}
	if !rubyBlank(email) {
		email = rubyStrip(email)
		if !isASCII(email) {
			s.handWriteToRails(w, r)
			return
		}
		email = strings.ToLower(email)
	}
	invitation := newInvitation{email: email, role: role}
	if !rubyBlank(email) {
		values, ok, err := s.invitationEmailValues(email)
		if err != nil {
			internalError(w, r, err)
			return
		}
		if !ok {
			s.handWriteToRails(w, r)
			return
		}
		invitation.emailValues = values
	}
	s.saveInvitation(w, r, invitation)
}

func (s *Server) saveInvitation(w http.ResponseWriter, r *http.Request, invitation newInvitation) {
	current := currentFrom(r.Context())
	ctx := r.Context()
	now := time.Now().Truncate(time.Microsecond)
	messages, err := s.invitationValidationErrors(ctx, current, invitation, now)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if len(messages) > 0 {
		writeError(w, http.StatusUnprocessableEntity, toSentence(messages))
		return
	}
	token, err := s.newInvitationToken(ctx)
	if err != nil {
		internalError(w, r, err)
		return
	}
	expiresAt := now.In(current.Location).AddDate(0, 0, invitationLifetimeInDays)
	var id string
	err = s.inTx(ctx, func(q *store.Queries) error {
		var err error
		id, err = insertInvitation(ctx, q, current, invitation, token, now, expiresAt)
		return err
	})
	if isPgError(err, pgUniqueViolation) {
		writeError(w, http.StatusUnprocessableEntity, msgInvitationNotSent)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	body := invitationJSON{ID: id, Email: &invitation.email, Role: &invitation.role, ExpiresAt: railsTime(expiresAt, current.Location)}
	url, err := acceptInvitationURL(r, token.plain)
	if err != nil {
		internalError(w, r, err)
		return
	}
	body.URL = &url
	writeJSON(w, http.StatusCreated, body)
}

// invitationValidationErrors are Invitation's validations on create, in
// order. The token is new and unique, and the inviter an admin.
func (s *Server) invitationValidationErrors(ctx context.Context, current *Current, invitation newInvitation, now time.Time) ([]string, error) {
	var messages []string
	if rubyBlank(invitation.email) {
		messages = append(messages, "Email can't be blank")
	}
	if !emailPattern.MatchString(invitation.email) {
		messages = append(messages, "Email is invalid")
	}
	if rubyBlank(invitation.role) {
		messages = append(messages, "Role can't be blank")
	}
	if !slices.Contains(invitationRoles, invitation.role) {
		messages = append(messages, "Role is not included in the list")
	}
	if rubyBlank(invitation.email) {
		return messages, nil
	}
	lookup := func(found bool, err error, message string) error {
		if err != nil {
			return fmt.Errorf("check invitations: %w", err)
		}
		if found {
			messages = append(messages, message)
		}
		return nil
	}
	familyParams := store.PendingInvitationInFamilyParams{Now: pgTimestamp(now), FamilyID: current.Family.ID, Emails: invitation.emailValues}
	found, err := s.queries.PendingInvitationInFamily(ctx, familyParams)
	if err := lookup(found, err, "Email has already been invited to this family"); err != nil {
		return nil, err
	}
	found, err = s.queries.PendingInvitationElsewhere(ctx, store.PendingInvitationElsewhereParams(familyParams))
	if err := lookup(found, err, "Email already has a pending invitation from another family"); err != nil {
		return nil, err
	}
	if invitation.email == strings.ToLower(rubyStrip(deref(current.User.Email))) {
		messages = append(messages, "Email can't be your own email address")
	}
	return messages, nil
}

type invitationToken struct{ plain, encrypted string }

// newInvitationToken is Invitation#generate_token: random until unused.
func (s *Server) newInvitationToken(ctx context.Context) (invitationToken, error) {
	for {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return invitationToken{}, fmt.Errorf("invitation token: %w", err)
		}
		plain := hex.EncodeToString(raw)
		encrypted, err := s.decryptor.Encrypt(plain, true)
		if err != nil {
			return invitationToken{}, fmt.Errorf("encrypt invitation token: %w", err)
		}
		used, err := s.queries.InvitationTokenExists(ctx, []string{encrypted, plain})
		if err != nil {
			return invitationToken{}, fmt.Errorf("check invitation token: %w", err)
		}
		if !used {
			return invitationToken{plain: plain, encrypted: encrypted}, nil
		}
	}
}

// insertInvitation runs the before_create callbacks, then inserts.
func insertInvitation(ctx context.Context, q *store.Queries, current *Current, invitation newInvitation, token invitationToken, now, expiresAt time.Time) (string, error) {
	err := q.DeleteExpiredInvitationDuplicates(ctx, store.DeleteExpiredInvitationDuplicatesParams{
		FamilyID: current.Family.ID, Now: pgTimestamp(now), Emails: invitation.emailValues,
	})
	if err != nil {
		return "", fmt.Errorf("delete expired invitations: %w", err)
	}
	id, err := q.InsertInvitation(ctx, store.InsertInvitationParams{
		Email:     &invitation.emailValues[0],
		Role:      &invitation.role,
		Token:     &token.encrypted,
		FamilyID:  current.Family.ID,
		InviterID: current.User.ID,
		ExpiresAt: pgTimestamp(expiresAt),
		Now:       pgTimestamp(now),
	})
	if err != nil {
		return "", fmt.Errorf("insert invitation: %w", err)
	}
	return id, nil
}

// destroyInvitation is FamilyController#destroy_invitation: pending or not.
func (s *Server) destroyInvitation(w http.ResponseWriter, r *http.Request, _ writeParams) {
	if !requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	id, found, leave := pathID(r)
	if leave {
		s.handWriteToRails(w, r)
		return
	}
	if found {
		id, err := s.queries.GetFamilyInvitation(ctx, store.GetFamilyInvitationParams{FamilyID: currentFrom(ctx).Family.ID, ID: id})
		if err == nil {
			err = s.inTx(ctx, func(q *store.Queries) error { return q.DeleteInvitation(ctx, id) })
			if err != nil {
				internalError(w, r, fmt.Errorf("delete invitation: %w", err))
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			internalError(w, r, fmt.Errorf("load invitation: %w", err))
			return
		}
	}
	writeError(w, http.StatusNotFound, msgNotFound)
}

// clearCache is FamilyController#clear_cache.
func (s *Server) clearCache(w http.ResponseWriter, r *http.Request, _ writeParams) {
	if !requireAdmin(w, r) {
		return
	}
	if s.jobs == nil || !acceptsJSONFirst(r) {
		s.handWriteToRails(w, r)
		return
	}
	familyID := currentFrom(r.Context()).Family.ID
	job := railsjobs.Job{Class: "DataCacheClearJob", Queue: "low_priority", Args: []any{railsjobs.Record("Family", familyID)}}
	if _, err := s.jobs.Enqueue(r.Context(), job); err != nil {
		internalError(w, r, fmt.Errorf("enqueue DataCacheClearJob: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
}

// acceptsJSONFirst says whether `head` would answer as JSON: Rails gives a
// bodiless response the content type of the request's first format, which
// Go only works out for an Accept header that starts with JSON.
func acceptsJSONFirst(r *http.Request) bool {
	first, _, _ := strings.Cut(r.Header.Get("Accept"), ",")
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(first))
	return err == nil && mediaType == "application/json"
}
