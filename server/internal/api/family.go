package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/guusli/visst/server/internal/store"
)

type option struct{ value, label string }

func (o option) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"value": o.value, "label": o.label})
}

type familySettingsJSON struct {
	ID                           string           `json:"id"`
	Name                         *string          `json:"name"`
	Currency                     *string          `json:"currency"`
	Country                      *string          `json:"country"`
	Timezone                     *string          `json:"timezone"`
	MonthStartDay                int32            `json:"month_start_day"`
	DefaultAccountSharing        string           `json:"default_account_sharing"`
	AutoGenerateTransactionNames bool             `json:"auto_generate_transaction_names"`
	Timezones                    []option         `json:"timezones"`
	Countries                    []option         `json:"countries"`
	Members                      []memberJSON     `json:"members"`
	Invitations                  []invitationJSON `json:"invitations"`
	InvitationsEmailed           bool             `json:"invitations_emailed"`
}

type memberJSON struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Email      *string `json:"email"`
	Role       string  `json:"role"`
	PictureURL *string `json:"picture_url"`
}

type invitationJSON struct {
	ID        string  `json:"id"`
	Email     *string `json:"email"`
	Role      *string `json:"role"`
	ExpiresAt string  `json:"expires_at"`
	URL       *string `json:"url"`
}

// errLeftToRails marks a family page Go cannot reproduce exactly.
var errLeftToRails = errors.New("left to Rails")

// getFamily serves the family settings. Rails answers when they include
// something Go does not reproduce: a member's profile picture (Active
// Storage), a time zone outside the usual list, or whether SMTP is ready.
func (s *Server) getFamily(w http.ResponseWriter, r *http.Request) {
	body, err := s.familySettings(r)
	if errors.Is(err, errLeftToRails) {
		s.answerByRails(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) familySettings(r *http.Request) (familySettingsJSON, error) {
	current := currentFrom(r.Context())
	ctx := r.Context()
	family, err := s.queries.GetFamilySettings(ctx, current.Family.ID)
	if err != nil {
		return familySettingsJSON{}, fmt.Errorf("load family: %w", err)
	}
	if !timezoneListed(family.Timezone) || s.smtpNeedsChecking() {
		return familySettingsJSON{}, errLeftToRails
	}
	members, err := s.familyMembers(ctx, family.ID)
	if err != nil {
		return familySettingsJSON{}, err
	}
	invitations, err := s.pendingInvitations(r, current, family.ID)
	if err != nil {
		return familySettingsJSON{}, err
	}
	return familySettingsJSON{
		ID:                           family.ID,
		Name:                         family.Name,
		Currency:                     family.Currency,
		Country:                      family.Country,
		Timezone:                     family.Timezone,
		MonthStartDay:                family.MonthStartDay,
		DefaultAccountSharing:        family.DefaultAccountSharing,
		AutoGenerateTransactionNames: family.AutoGenerateTransactionNames,
		Timezones:                    timezoneOptions,
		Countries:                    countryOptions,
		Members:                      members,
		Invitations:                  invitations,
		InvitationsEmailed:           !s.config.SelfHosted,
	}, nil
}

// A saved zone outside the list is added to it by Rails, which needs its
// standard offset; Go leaves that to Rails.
func timezoneListed(timezone *string) bool {
	if timezone == nil || rubyBlank(*timezone) {
		return true
	}
	return slices.ContainsFunc(timezoneOptions, func(o option) bool { return o.value == *timezone })
}

// Invitation.emailable?: a self-hosted server emails invitations only when
// ConfigurationHealth finds SMTP configured. Without SMTP_ADDRESS it never
// is; with it, Rails checks the rest.
func (s *Server) smtpNeedsChecking() bool {
	return s.config.SelfHosted && envPresent("SMTP_ADDRESS")
}

func (s *Server) familyMembers(ctx context.Context, familyID string) ([]memberJSON, error) {
	rows, err := s.queries.ListActiveMembers(ctx, familyID)
	if err != nil {
		return nil, fmt.Errorf("load members: %w", err)
	}
	members := make([]memberJSON, 0, len(rows))
	for _, row := range rows {
		if row.HasPicture {
			return nil, errLeftToRails
		}
		member, err := s.newMemberJSON(row)
		if err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, nil
}

func (s *Server) newMemberJSON(row store.ListActiveMembersRow) (memberJSON, error) {
	for _, field := range []**string{&row.Email, &row.FirstName, &row.LastName} {
		if err := s.decryptInPlace(field); err != nil {
			return memberJSON{}, fmt.Errorf("decrypt member %s: %w", row.ID, err)
		}
	}
	return memberJSON{
		ID:    row.ID,
		Name:  displayName(row.FirstName, row.LastName, row.Email),
		Email: row.Email,
		Role:  row.Role,
	}, nil
}

func (s *Server) pendingInvitations(r *http.Request, current *Current, familyID string) ([]invitationJSON, error) {
	rows, err := s.queries.ListPendingInvitations(r.Context(), store.ListPendingInvitationsParams{FamilyID: familyID, Now: pgTimestamp(time.Now())})
	if err != nil {
		return nil, fmt.Errorf("load invitations: %w", err)
	}
	showLinks := s.config.SelfHosted && isAdmin(current.User.Role)
	invitations := make([]invitationJSON, 0, len(rows))
	for _, row := range rows {
		invitation, err := s.newInvitationJSON(r, row, current.Location, showLinks)
		if err != nil {
			return nil, err
		}
		invitations = append(invitations, invitation)
	}
	return invitations, nil
}

// The link lets anyone who has it join, so only admins get it.
func (s *Server) newInvitationJSON(r *http.Request, row store.ListPendingInvitationsRow, location *time.Location, showLink bool) (invitationJSON, error) {
	for _, field := range []**string{&row.Email, &row.Token} {
		if err := s.decryptInPlace(field); err != nil {
			return invitationJSON{}, fmt.Errorf("decrypt invitation %s: %w", row.ID, err)
		}
	}
	invitation := invitationJSON{ID: row.ID, Email: row.Email, Role: row.Role, ExpiresAt: railsTime(row.ExpiresAt.Time, location)}
	if !showLink {
		return invitation, nil
	}
	url, err := acceptInvitationURL(r, deref(row.Token))
	if errors.Is(err, errForwardedHeader) {
		return invitationJSON{}, errLeftToRails
	}
	if err != nil {
		return invitationJSON{}, err
	}
	invitation.URL = &url
	return invitation, nil
}

func acceptInvitationURL(r *http.Request, token string) (string, error) {
	base, err := railsBaseURL(r)
	if err != nil {
		return "", err
	}
	return base + "/invitations/" + escapePathSegment(token) + "/accept", nil
}

// User#admin?: super admins count as admins.
func isAdmin(role string) bool {
	return role == "admin" || role == "super_admin"
}

func (s *Server) decryptInPlace(field **string) error {
	if *field == nil {
		return nil
	}
	plain, err := s.decryptor.Decrypt(**field)
	if err != nil {
		return err
	}
	*field = &plain
	return nil
}
