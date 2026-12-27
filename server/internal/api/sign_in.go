package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/store"
	"github.com/guusli/visst/server/internal/webauthn"
)

const (
	msgInvalidCredentials = "Invalid email or password."
	msgAccountDeactivated = "This account has been deactivated. Please contact an administrator."
	msgInvalidPasskey     = "Could not sign in with that passkey. Please try again or use your password."

	passkeyLoginChallengeKey = "passkey_login_challenge"
	signInLimit              = 10
	passkeyOptionsLimit      = 30
	sessionCookieLifetime    = 20 * 365 * 24 * time.Hour
)

// errSignInRefused is a sign-in whose user was deactivated, or whose
// password changed, between the check and the new session.
var errSignInRefused = errors.New("sign-in refused")

// unusedDigest is compared when there is no user or no password, so the
// time an answer takes does not tell which emails have an account.
var unusedDigest = func() string {
	digest, err := bcrypt.GenerateFromPassword([]byte("no such user"), bcryptCost)
	if err != nil {
		panic(fmt.Sprintf("hash unused password: %v", err))
	}
	return string(digest)
}()

// signIn is POST /session: email and password.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request, req *publicRequest) {
	email, _ := req.params.stringValue("email")
	password, _ := req.params.stringValue("password")
	email = normalizeEmail(email)
	if !s.publicAttemptAllowed(w, signInLimit, "sign-in/ip:"+req.ip, "sign-in/email:"+email) {
		return
	}
	ctx := r.Context()
	user, found, err := s.findUserByEmail(ctx, email)
	if err != nil {
		internalError(w, r, err)
		return
	}
	digest := &unusedDigest
	if found && user.PasswordDigest != nil && !rubyBlank(*user.PasswordDigest) {
		digest = user.PasswordDigest
	}
	if !challengeMatches(password, digest) || digest == &unusedDigest {
		writeError(w, http.StatusUnprocessableEntity, msgInvalidCredentials)
		return
	}
	if !user.Active {
		writeError(w, http.StatusUnprocessableEntity, msgAccountDeactivated)
		return
	}
	s.completeSignIn(w, r, req, user.ID, user.PasswordDigest, msgInvalidCredentials)
}

func normalizeEmail(email string) string {
	return strings.ToLower(rubyStrip(email))
}

// findUserByEmail finds the user by the encrypted email, or by the plain
// one for a row from before encryption.
func (s *Server) findUserByEmail(ctx context.Context, email string) (store.FindUserForSignInRow, bool, error) {
	if !emailPattern.MatchString(email) {
		return store.FindUserForSignInRow{}, false, nil
	}
	encrypted, err := s.decryptor.Encrypt(email, true)
	if errors.Is(err, railscompat.ErrCompressedDeterministic) {
		return store.FindUserForSignInRow{}, false, nil
	}
	if err != nil {
		return store.FindUserForSignInRow{}, false, fmt.Errorf("encrypt email: %w", err)
	}
	user, err := s.queries.FindUserForSignIn(ctx, []string{encrypted, email})
	if errors.Is(err, pgx.ErrNoRows) {
		return user, false, nil
	}
	if err != nil {
		return user, false, fmt.Errorf("find user: %w", err)
	}
	return user, true, nil
}

type passkeyRequestOptions struct {
	Challenge        string                `json:"challenge"`
	Timeout          int                   `json:"timeout"`
	RPID             string                `json:"rpId"`
	AllowCredentials []passkeyCredentialID `json:"allowCredentials"`
	UserVerification string                `json:"userVerification"`
}

// passkeySignInOptions is POST /session/passkey-options. The browser finds
// the passkey itself, so nothing here depends on who is signing in.
func (s *Server) passkeySignInOptions(w http.ResponseWriter, r *http.Request, req *publicRequest) {
	if !s.publicAttemptAllowed(w, passkeyOptionsLimit, "passkey-options/ip:"+req.ip) {
		return
	}
	challenge, err := randomBase64URL(32)
	if err != nil {
		internalError(w, r, err)
		return
	}
	req.session[passkeyLoginChallengeKey] = challenge
	if err := s.rewriteRailsSession(w, req.session); err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": passkeyRequestOptions{
		Challenge: challenge, Timeout: 300000, RPID: s.config.WebAuthn.ID,
		AllowCredentials: []passkeyCredentialID{}, UserVerification: "required",
	}})
}

// passkeySignIn is POST /session/passkey.
func (s *Server) passkeySignIn(w http.ResponseWriter, r *http.Request, req *publicRequest) {
	if !s.publicAttemptAllowed(w, signInLimit, "passkey/ip:"+req.ip) {
		return
	}
	challenge, _ := req.session[passkeyLoginChallengeKey].(string)
	delete(req.session, passkeyLoginChallengeKey)
	if err := s.rewriteRailsSession(w, req.session); err != nil {
		internalError(w, r, err)
		return
	}
	userID, err := s.verifyPasskeySignIn(r.Context(), req.params["credential"], challenge)
	if errors.Is(err, webauthn.ErrInvalidAssertion) {
		slog.Info("passkey sign-in refused", "err", err)
		writeError(w, http.StatusUnprocessableEntity, msgInvalidPasskey)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	s.completeSignIn(w, r, req, userID, nil, msgInvalidPasskey)
}

// verifyPasskeySignIn returns the user the passkey belongs to. The passkey
// is looked up under that user, so one account's user handle never pairs
// with another's passkey.
func (s *Server) verifyPasskeySignIn(ctx context.Context, credential any, challenge string) (string, error) {
	assertion, err := webauthn.ParseAssertion(credential)
	if err != nil {
		return "", err
	}
	user, err := s.queries.FindUserByWebauthnID(ctx, assertion.UserHandle)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !user.Active) {
		return "", fmt.Errorf("%w: no active user", webauthn.ErrInvalidAssertion)
	}
	if err != nil {
		return "", fmt.Errorf("find passkey user: %w", err)
	}
	return user.ID, s.inTx(ctx, func(q *store.Queries) error {
		return s.usePasskey(ctx, q, user.ID, assertion, challenge)
	})
}

func (s *Server) usePasskey(ctx context.Context, q *store.Queries, userID string, assertion webauthn.Assertion, challenge string) error {
	passkey, err := q.LockPasskeyForSignIn(ctx, store.LockPasskeyForSignInParams{UserID: userID, CredentialID: assertion.CredentialID})
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: unknown passkey", webauthn.ErrInvalidAssertion)
	}
	if err != nil {
		return fmt.Errorf("lock passkey: %w", err)
	}
	if passkey.SignCount < 0 || passkey.SignCount > math.MaxUint32 {
		return fmt.Errorf("passkey %s has sign count %d", passkey.ID, passkey.SignCount)
	}
	signCount, err := s.config.WebAuthn.VerifyAssertion(assertion, challenge, passkey.PublicKey, uint32(passkey.SignCount))
	if err != nil {
		return err
	}
	err = q.RecordPasskeyUse(ctx, store.RecordPasskeyUseParams{ID: passkey.ID, SignCount: int64(signCount), UsedAt: pgTimestamp(railsNow())})
	if err != nil {
		return fmt.Errorf("record passkey use: %w", err)
	}
	return nil
}

// completeSignIn starts the user's session and answers 204. checkedDigest is
// the password digest the password was checked against, nil for a passkey.
func (s *Server) completeSignIn(w http.ResponseWriter, r *http.Request, req *publicRequest, userID string, checkedDigest *string, refusal string) {
	ctx := r.Context()
	var sessionID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		var err error
		sessionID, err = s.startSession(ctx, q, userID, checkedDigest, req.ip, r.UserAgent())
		return err
	})
	if errors.Is(err, errSignInRefused) {
		writeError(w, http.StatusUnprocessableEntity, refusal)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.setSignedInCookies(w, sessionID); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// startSession is the one place a session is made. Under the user's row lock
// it refuses a user deactivated, or a password changed, since the check: the
// password change has already ended every other session by then.
func (s *Server) startSession(ctx context.Context, q *store.Queries, userID string, checkedDigest *string, ip, userAgent string) (string, error) {
	user, err := q.LockUserForSignIn(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errSignInRefused
	}
	if err != nil {
		return "", fmt.Errorf("lock user: %w", err)
	}
	if !user.Active || (checkedDigest != nil && deref(user.PasswordDigest) != *checkedDigest) {
		return "", errSignInRefused
	}
	agent, err := s.encryptOptional(presence(&userAgent))
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(ip))
	now := pgTimestamp(railsNow())
	sessionID, err := q.InsertSession(ctx, store.InsertSessionParams{
		UserID: userID, UserAgent: agent, IpAddress: &ip, IpAddressDigest: new(hex.EncodeToString(digest[:])), Now: now,
	})
	if err != nil {
		return "", fmt.Errorf("insert session: %w", err)
	}
	if err := q.RecordSignIn(ctx, store.RecordSignInParams{ID: userID, Now: now}); err != nil {
		return "", fmt.Errorf("record sign-in: %w", err)
	}
	return sessionID, nil
}

// setSignedInCookies sets the session token and replaces the browser's
// session with a new one, so nothing planted before signing in survives.
func (s *Server) setSignedInCookies(w http.ResponseWriter, sessionID string) error {
	expires := time.Now().Add(sessionCookieLifetime)
	value, err := s.cookies.SignCookie(sessionTokenCookie, sessionID, expires)
	if err != nil {
		return err
	}
	if err := s.rewriteRailsSession(w, map[string]any{}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionTokenCookie, Value: value, Path: "/", Expires: expires, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.config.SecureCookies,
	})
	return nil
}
