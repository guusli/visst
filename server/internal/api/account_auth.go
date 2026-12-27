package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgRateLimited           = "Too many attempts. Please wait a minute and try again."
	msgPasswordTooShort      = "Password is too short (minimum is 8 characters)"
	msgCurrentPasswordWrong  = "Current Password is invalid"
	msgPasswordTooLong       = "Password is too long (maximum is 72 bytes; accented letters and emoji take more than one byte)"
	msgPasswordMissingCase   = "Password must include both uppercase and lowercase letters"
	msgPasswordMissingNumber = "Password must include at least one number"
	msgPasswordMissingChar   = "Password must include at least one special character"
	msgCannotDeactivateAdmin = "Admin cannot delete account while other users are present. Please delete all members first."

	passwordRateLimit  = 10
	passwordRateWindow = time.Minute
	passwordMinLength  = 8
	passwordMaxBytes   = 72
	bcryptCost         = 12
)

var (
	bcryptDigest      = regexp.MustCompile(`^\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}$`)
	passwordUppercase = regexp.MustCompile(`[A-Z]`)
	passwordLowercase = regexp.MustCompile(`[a-z]`)
	passwordDigit     = regexp.MustCompile(`[0-9]`)
	passwordSpecial   = regexp.MustCompile(`[!@#$%^&*(),.?":{}|<>]`)
)

// updatePassword changes the password when the current one is given, logs it
// and ends every other session.
func (s *Server) updatePassword(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := req.current
	user, err := s.queries.GetUserForAuthWrite(ctx, current.User.ID)
	if err != nil {
		internalError(w, r, fmt.Errorf("load user: %w", err))
		return
	}
	if !goChecksDigest(user.PasswordDigest) {
		internalError(w, r, errors.New("the password digest is not bcrypt"))
		return
	}
	if !s.userAttemptAllowed("password", current.User.ID, passwordRateLimit, passwordRateWindow) {
		writeError(w, http.StatusTooManyRequests, msgRateLimited)
		return
	}
	password, currentPassword, err := passwordParams(req.params)
	if err != nil {
		writeFailedParam(w, err)
		return
	}
	if messages := passwordErrors(password, currentPassword, user.PasswordDigest); len(messages) > 0 {
		writeError(w, http.StatusUnprocessableEntity, toSentence(messages))
		return
	}
	audit := passwordAudit{email: deref(current.User.Email), ip: clientIP(r), userAgent: railsUserAgent(r)}
	if err := s.changePassword(ctx, current, password, audit); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// goChecksDigest is whether Go checks a password against the digest as
// bcrypt-ruby does: none (no password) or a $2a$, $2b$ or $2y$ digest. Rails
// raises on a digest bcrypt-ruby cannot read.
func goChecksDigest(digest *string) bool {
	if digest == nil || rubyBlank(*digest) {
		return true
	}
	if !bcryptDigest.MatchString(*digest) {
		return false
	}
	cost, err := bcrypt.Cost([]byte(*digest))
	return err == nil && cost >= bcrypt.MinCost && cost <= bcrypt.MaxCost
}

func passwordParams(params writeParams) (string, string, error) {
	password, ok := params.stringValue("password")
	if !ok {
		return "", "", invalidParam("password")
	}
	currentPassword, ok := params.stringValue("current_password")
	if !ok {
		return "", "", invalidParam("current_password")
	}
	if rubyBlank(password) {
		return "", "", invalidParam("password")
	}
	return password, currentPassword, nil
}

func writeFailedParam(w http.ResponseWriter, err error) {
	writeError(w, http.StatusUnprocessableEntity, err.Error())
}

// passwordErrors are User's validation messages for a new password set with
// a password_challenge, in the order the validations are declared.
func passwordErrors(password, challenge string, digest *string) []string {
	messages := []string{}
	if utf8.RuneCountInString(password) < passwordMinLength {
		messages = append(messages, msgPasswordTooShort)
	}
	if !challengeMatches(challenge, digest) {
		messages = append(messages, msgCurrentPasswordWrong)
	}
	if len(password) > passwordMaxBytes {
		messages = append(messages, msgPasswordTooLong)
	}
	if !passwordUppercase.MatchString(password) || !passwordLowercase.MatchString(password) {
		messages = append(messages, msgPasswordMissingCase)
	}
	if !passwordDigit.MatchString(password) {
		messages = append(messages, msgPasswordMissingNumber)
	}
	if !passwordSpecial.MatchString(password) {
		messages = append(messages, msgPasswordMissingChar)
	}
	return messages
}

// challengeMatches is BCrypt::Password#is_password?, which hashes only the
// first 72 bytes. For valid UTF-8 Go's bcrypt gives what bcrypt-ruby's
// crypt_blowfish does: their $2a$ results only differ for 0xFF bytes.
func challengeMatches(challenge string, digest *string) bool {
	if digest == nil || rubyBlank(*digest) {
		return false
	}
	secret := []byte(challenge)
	if len(secret) > passwordMaxBytes {
		secret = secret[:passwordMaxBytes]
	}
	return bcrypt.CompareHashAndPassword([]byte(*digest), secret) == nil
}

type passwordAudit struct {
	email     string
	ip        string
	userAgent *string
}

func (s *Server) changePassword(ctx context.Context, current *Current, password string, audit passwordAudit) error {
	digest, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	log, err := s.passwordChangedLog(current.User.ID, audit)
	if err != nil {
		return err
	}
	now := pgTimestamp(railsNow())
	log.Now = now
	return s.inTx(ctx, func(q *store.Queries) error {
		params := store.UpdateUserPasswordParams{ID: current.User.ID, PasswordDigest: new(string(digest)), UpdatedAt: now}
		if err := q.UpdateUserPassword(ctx, params); err != nil {
			return fmt.Errorf("update password: %w", err)
		}
		if err := q.InsertSecurityAuditLog(ctx, log); err != nil {
			return fmt.Errorf("insert security audit log: %w", err)
		}
		deleted, err := q.DeleteOtherSessions(ctx, store.DeleteOtherSessionsParams{UserID: current.User.ID, KeepID: current.SessionID})
		if err != nil {
			return fmt.Errorf("delete other sessions: %w", err)
		}
		return decrementSessionsCount(ctx, q, current.User.ID, deleted)
	})
}

// passwordChangedLog is SecurityAuditLog.log_password_changed! for the
// user's own change: no actor in the metadata. The address and user agent
// come from request headers, which Rails holds as binary strings.
func (s *Server) passwordChangedLog(userID string, audit passwordAudit) (store.InsertSecurityAuditLogParams, error) {
	log := store.InsertSecurityAuditLogParams{UserID: &userID, EventType: "password_changed"}
	email, err := s.decryptor.Encrypt(audit.email, false)
	if err != nil {
		return log, fmt.Errorf("security audit log email: %w", err)
	}
	ip, err := s.decryptor.EncryptBinary(audit.ip)
	if err != nil {
		return log, fmt.Errorf("security audit log ip: %w", err)
	}
	log.UserEmail, log.IpAddress = &email, &ip
	if audit.userAgent != nil {
		agent, err := s.decryptor.EncryptBinary(*audit.userAgent)
		if err != nil {
			return log, fmt.Errorf("security audit log user agent: %w", err)
		}
		log.UserAgent = &agent
	}
	return log, nil
}

func decrementSessionsCount(ctx context.Context, q *store.Queries, userID string, destroyed int64) error {
	if destroyed == 0 {
		return nil
	}
	params := store.DecrementSessionsCountParams{ID: userID, By: int32(destroyed)}
	if err := q.DecrementSessionsCount(ctx, params); err != nil {
		return fmt.Errorf("decrement sessions count: %w", err)
	}
	return nil
}

// railsUserAgent is request.user_agent&.truncate(500). The header is a
// binary string in Rails, so it is cut by bytes.
func railsUserAgent(r *http.Request) *string {
	values, ok := r.Header["User-Agent"]
	if !ok {
		return nil
	}
	agent := strings.Join(values, ", ")
	if len(agent) > 500 {
		agent = agent[:497] + "..."
	}
	return &agent
}

// destroySession is MeController#destroy_session: sign_out.
func (s *Server) destroySession(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if err := s.signOut(r.Context(), req.current); err != nil {
		internalError(w, r, err)
		return
	}
	s.deleteSessionTokenCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// signOut is Current.session.destroy with its counter cache.
func (s *Server) signOut(ctx context.Context, current *Current) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		deleted, err := q.DeleteSession(ctx, current.SessionID)
		if err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
		return decrementSessionsCount(ctx, q, current.User.ID, deleted)
	})
}
