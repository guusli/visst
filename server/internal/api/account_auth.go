package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/railsjobs"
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
	userRoles         = []string{"guest", "member", "admin", "super_admin"}
	accountOrderKeys  = []string{"name_asc", "name_desc", "balance_asc", "balance_desc", "manual"}
	bcryptDigest      = regexp.MustCompile(`^\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}$`)
	passwordUppercase = regexp.MustCompile(`[A-Z]`)
	passwordLowercase = regexp.MustCompile(`[a-z]`)
	passwordDigit     = regexp.MustCompile(`[0-9]`)
	passwordSpecial   = regexp.MustCompile(`[!@#$%^&*(),.?":{}|<>]`)
)

// updatePassword is MeController#update_password behind its rate_limit:
// has_secure_password with the password_challenge, a SecurityAuditLog row
// and the end of every other session, in one transaction.
func (s *Server) updatePassword(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := req.current
	user, ok, err := s.userSavableByGo(ctx, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	remoteIP, ipOK := railsRemoteIP(r)
	if !ok || !ipOK || !goChecksDigest(user.PasswordDigest) {
		s.handWriteToRails(w, r)
		return
	}
	if s.passwordRateLimited(ctx, current.User.ID) {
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
	audit := passwordAudit{email: deref(current.User.Email), ip: remoteIP, userAgent: railsUserAgent(r)}
	if err := s.changePassword(ctx, current, password, audit); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// userSavableByGo loads what User validates on every save. ok is false when
// Rails would find the user as saved invalid, or has a profile picture to
// validate: Go leaves such a user's saves to Rails.
func (s *Server) userSavableByGo(ctx context.Context, current *Current) (store.GetUserForAuthWriteRow, bool, error) {
	user, err := s.queries.GetUserForAuthWrite(ctx, current.User.ID)
	if err != nil {
		return user, false, fmt.Errorf("load user: %w", err)
	}
	email := deref(current.User.Email)
	ok := !user.HasPicture &&
		isASCII(email) && emailPattern.MatchString(email) &&
		slices.Contains(periodKeys, user.DefaultPeriod) &&
		user.DefaultAccountOrder != nil && slices.Contains(accountOrderKeys, *user.DefaultAccountOrder) &&
		slices.Contains(userRoles, user.Role)
	return user, ok, nil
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

// passwordRateLimited is the controller's rate_limit: 10 a minute per user,
// counted in Rails.cache under Rails' key, so Go and Rails count together.
// Like Rails' failsafe, a Redis error lets the request through.
func (s *Server) passwordRateLimited(ctx context.Context, userID string) bool {
	key := "rate-limit:api/v1/me:" + userID
	count, err := s.jobs.IncrementCache(ctx, key, passwordRateWindow)
	if err != nil {
		slog.Error("password rate limit", "err", err)
		return false
	}
	return count > passwordRateLimit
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

// destroyMe is MeController#destroy: User#deactivate, whose commit enqueues
// UserPurgeJob, then sign_out.
func (s *Server) destroyMe(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := req.current
	_, ok, err := s.userSavableByGo(ctx, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	email, err := s.deactivatedEmail(deref(current.User.Email))
	if errors.Is(err, errLeaveToRails) || !ok {
		s.handWriteToRails(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	err = s.deactivate(ctx, current, email)
	if s.writeFailed(w, r, err) {
		return
	}
	job := railsjobs.Job{
		Class: "UserPurgeJob", Queue: "low_priority",
		Args: []any{railsjobs.Record("User", current.User.ID)}, Timezone: jobTimezone(current),
	}
	if _, err := s.enqueueJobAnywhere(ctx, job); err != nil {
		internalError(w, r, fmt.Errorf("enqueue UserPurgeJob: %w", err))
		return
	}
	s.destroySession(w, r, req)
}

// deactivatedEmail is User#deactivated_email as the email column stores it:
// normalized, then encrypted deterministically.
func (s *Server) deactivatedEmail(email string) (string, error) {
	id, err := newRandomUUID()
	if err != nil {
		return "", err
	}
	deactivated := strings.ToLower(rubyStrip(strings.ReplaceAll(email, "@", "-deactivated-"+id+"@")))
	encrypted, err := s.decryptor.Encrypt(deactivated, true)
	if errors.Is(err, railscompat.ErrCompressedDeterministic) {
		return "", errLeaveToRails
	}
	if err != nil {
		return "", fmt.Errorf("encrypt email: %w", err)
	}
	return encrypted, nil
}

// deactivate is update(active: false, email:) with the validations that
// deactivating runs: can_deactivate, then the last super admin invariant
// under its lock.
func (s *Server) deactivate(ctx context.Context, current *Current, email string) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		messages, err := deactivationErrors(ctx, q, current)
		if err != nil {
			return err
		}
		if len(messages) > 0 {
			return recordInvalid(messages)
		}
		params := store.DeactivateUserParams{ID: current.User.ID, Email: &email, UpdatedAt: pgTimestamp(railsNow())}
		if err := q.DeactivateUser(ctx, params); err != nil {
			return fmt.Errorf("deactivate user: %w", err)
		}
		return nil
	})
}

func deactivationErrors(ctx context.Context, q *store.Queries, current *Current) ([]string, error) {
	messages := []string{}
	role := current.User.Role
	if role == "admin" || role == "super_admin" {
		count, err := q.CountFamilyUsers(ctx, current.User.FamilyID)
		if err != nil {
			return nil, fmt.Errorf("count family users: %w", err)
		}
		if count > 1 {
			messages = append(messages, msgCannotDeactivateAdmin)
		}
	}
	if role == "super_admin" {
		ids, err := q.LockActiveSuperAdminIDs(ctx)
		if err != nil {
			return nil, fmt.Errorf("lock super admins: %w", err)
		}
		if len(ids) <= 1 && slices.Contains(ids, current.User.ID) {
			messages = append(messages, msgLastSuperAdmin)
		}
	}
	return messages, nil
}

func newRandomUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random uuid: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}
