package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgInvitationGone = "This invitation has expired or was already used. Ask for a new one."
	msgEmailTaken     = "Email has already been taken"
	maxPersonName     = 255
	uniqueViolation   = "23505"
	noUserID          = "00000000-0000-0000-0000-000000000000"
)

type invitationPreview struct {
	Email      string `json:"email"`
	FamilyName string `json:"family_name"`
}

// showInvitation is POST /invitations/lookup: what the join page shows. The
// token goes in the body, so it stays out of access logs.
func (s *Server) showInvitation(w http.ResponseWriter, r *http.Request, req *publicRequest) {
	if !s.publicAttemptAllowed(w, passkeyOptionsLimit, "invitation/ip:"+req.ip) {
		return
	}
	invitation, err := s.pendingInvitation(r.Context(), req.params)
	if s.writeFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, invitationPreview{Email: deref(invitation.Email), FamilyName: deref(invitation.FamilyName)})
}

func (s *Server) pendingInvitation(ctx context.Context, params writeParams) (store.FindPendingInvitationRow, error) {
	token, _ := params.stringValue("token")
	if token == "" || !isASCII(token) || len(token) > 100 {
		return store.FindPendingInvitationRow{}, unprocessableError(msgInvitationGone)
	}
	encrypted, err := s.decryptor.Encrypt(token, true)
	if err != nil {
		return store.FindPendingInvitationRow{}, fmt.Errorf("encrypt invitation token: %w", err)
	}
	invitation, err := s.queries.FindPendingInvitation(ctx, store.FindPendingInvitationParams{
		Tokens: []string{encrypted, token}, Now: pgTimestamp(railsNow()),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return invitation, unprocessableError(msgInvitationGone)
	}
	if err != nil {
		return invitation, fmt.Errorf("find invitation: %w", err)
	}
	if err := s.decryptInPlace(&invitation.Email); err != nil {
		return invitation, fmt.Errorf("decrypt invitation: %w", err)
	}
	return invitation, nil
}

// acceptInvitation is POST /invitations/accept: it makes the invited user
// and signs them in.
func (s *Server) acceptInvitation(w http.ResponseWriter, r *http.Request, req *publicRequest) {
	if !s.publicAttemptAllowed(w, signInLimit, "join/ip:"+req.ip) {
		return
	}
	ctx := r.Context()
	invitation, err := s.pendingInvitation(ctx, req.params)
	if s.writeFailed(w, r, err) {
		return
	}
	user, err := invitedUser(invitation, req.params)
	if s.writeFailed(w, r, err) {
		return
	}
	var userID string
	err = s.inTx(ctx, func(q *store.Queries) error {
		accepted, err := q.AcceptInvitation(ctx, store.AcceptInvitationParams{ID: invitation.ID, Now: pgTimestamp(railsNow())})
		if err != nil {
			return fmt.Errorf("accept invitation: %w", err)
		}
		if accepted == 0 {
			return unprocessableError(msgInvitationGone)
		}
		userID, err = s.insertUser(ctx, q, user)
		return err
	})
	if s.writeFailed(w, r, err) {
		return
	}
	s.completeSignIn(w, r, req, userID, nil, msgInvitationGone)
}

// newUser is a user to make, their password not hashed yet.
type newUser struct {
	familyID, email, role, password string
	firstName, lastName             *string
}

// invitedUser takes the email, role and family from the invitation, never
// from the request.
func invitedUser(invitation store.FindPendingInvitationRow, params writeParams) (newUser, error) {
	password, _ := params.stringValue("password")
	user := newUser{
		familyID: invitation.FamilyID, email: normalizeEmail(deref(invitation.Email)),
		role: deref(invitation.Role), password: password,
	}
	var err error
	if user.firstName, err = personName(params, "first_name"); err != nil {
		return user, err
	}
	user.lastName, err = personName(params, "last_name")
	return user, err
}

func personName(params writeParams, field string) (*string, error) {
	value, _ := params.stringValue(field)
	value = rubyStrip(value)
	if utf8.RuneCountInString(value) > maxPersonName {
		return nil, invalidParam(field)
	}
	return presence(&value), nil
}

// insertUser makes a user and shares with them what the family shares.
func (s *Server) insertUser(ctx context.Context, q *store.Queries, user newUser) (string, error) {
	if messages := newPasswordErrors(user.password); len(messages) > 0 {
		return "", recordInvalid(messages)
	}
	email, err := s.availableEmail(ctx, q, user.email)
	if err != nil {
		return "", err
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(user.password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	firstName, err := s.encryptOptional(user.firstName)
	if err != nil {
		return "", err
	}
	lastName, err := s.encryptOptional(user.lastName)
	if err != nil {
		return "", err
	}
	now := pgTimestamp(railsNow())
	id, err := q.InsertUser(ctx, store.InsertUserParams{
		FamilyID: user.familyID, Email: &email, PasswordDigest: new(string(digest)), Role: user.role,
		FirstName: firstName, LastName: lastName, Now: now,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return "", recordInvalid([]string{msgEmailTaken})
	}
	if err != nil {
		return "", fmt.Errorf("insert user: %w", err)
	}
	permission := "read_write"
	if user.role == "guest" {
		permission = "read_only"
	}
	err = q.ShareFamilyAccountsWithUser(ctx, store.ShareFamilyAccountsWithUserParams{
		UserID: id, FamilyID: user.familyID, Permission: permission, Now: now,
	})
	if err != nil {
		return "", fmt.Errorf("share accounts: %w", err)
	}
	return id, nil
}

// availableEmail is the email encrypted for the users table, once no other
// user has it.
func (s *Server) availableEmail(ctx context.Context, q *store.Queries, email string) (string, error) {
	emails, ok, err := s.invitationEmailValues(email)
	if err != nil {
		return "", err
	}
	if !ok || !emailPattern.MatchString(email) {
		return "", recordInvalid([]string{"Email is invalid"})
	}
	taken, err := q.EmailTakenByOther(ctx, store.EmailTakenByOtherParams{Emails: emails, ID: noUserID})
	if err != nil {
		return "", fmt.Errorf("email uniqueness: %w", err)
	}
	if taken {
		return "", recordInvalid([]string{msgEmailTaken})
	}
	return emails[0], nil
}

// newPasswordErrors are the rules for a password that replaces none.
func newPasswordErrors(password string) []string {
	messages := []string{}
	for _, message := range passwordErrors(password, "", nil) {
		if message != msgCurrentPasswordWrong {
			messages = append(messages, message)
		}
	}
	return messages
}
