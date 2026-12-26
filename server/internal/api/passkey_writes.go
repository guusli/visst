package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/store"
	"github.com/guusli/visst/server/internal/webauthn"
)

const (
	msgPasskeyFailure         = "Could not save that passkey or security key. Please try again."
	msgPasskeyInvalidPassword = "That password is not correct."
	msgPasskeyRateLimited     = "Too many attempts. Please wait a minute and try again."
	defaultPasskeyName        = "Security key"

	webauthnChallengeKey  = "webauthn_registration_challenge"
	passkeyRateLimit      = 10
	passkeyRateWindow     = time.Minute
	maxPasskeyNameLength  = 80
	bcryptMaxPasswordSize = 72
)

// BCrypt::Password.valid_hash?, for the versions Go's bcrypt reads as the
// bcrypt gem does.
var railsBcryptDigest = regexp.MustCompile(`\A\$2[aby]\$[0-9]{2}\$[A-Za-z0-9./]{53}\z`)

// The gem's default RelyingParty algorithms: ES256, PS256, RS256.
var passkeyAlgorithms = []int{-7, -37, -257}

// passkeyOptions is PublicKeyCredential::CreationOptions#as_json for the
// controller's arguments, keys in the gem's order.
type passkeyOptions struct {
	Challenge              string                `json:"challenge"`
	Timeout                int                   `json:"timeout"`
	Extensions             struct{}              `json:"extensions"`
	RP                     passkeyRP             `json:"rp"`
	User                   passkeyUser           `json:"user"`
	PubKeyCredParams       []passkeyCredParam    `json:"pubKeyCredParams"`
	Attestation            string                `json:"attestation"`
	AuthenticatorSelection passkeySelection      `json:"authenticatorSelection"`
	ExcludeCredentials     []passkeyCredentialID `json:"excludeCredentials"`
}

type passkeyRP struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

type passkeyUser struct {
	Name        string `json:"name"`
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

type passkeyCredParam struct {
	Type string `json:"type"`
	Alg  int    `json:"alg"`
}

type passkeySelection struct {
	ResidentKey      string `json:"residentKey"`
	UserVerification string `json:"userVerification"`
}

type passkeyCredentialID struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// passkeyOptionsCreate is Api::V1::PasskeysController#options.
func (s *Server) passkeyOptionsCreate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if !s.passkeyGuardsPass(w, r, req, "password-check") {
		return
	}
	ctx := r.Context()
	webauthnID, err := s.ensureWebauthnID(ctx, req.current.User.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	excluded, err := s.queries.ListPasskeyCredentialIDs(ctx, req.current.User.ID)
	if err != nil {
		internalError(w, r, fmt.Errorf("list passkey credential ids: %w", err))
		return
	}
	challenge, err := randomBase64URL(32)
	if err != nil {
		internalError(w, r, err)
		return
	}
	req.session[webauthnChallengeKey] = challenge
	if err := s.rewriteRailsSession(w, req.session); err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": s.passkeyOptions(req.current, webauthnID, excluded, challenge)})
}

func (s *Server) passkeyOptions(current *Current, webauthnID string, excluded []string, challenge string) passkeyOptions {
	params := make([]passkeyCredParam, 0, len(passkeyAlgorithms))
	for _, alg := range passkeyAlgorithms {
		params = append(params, passkeyCredParam{Type: "public-key", Alg: alg})
	}
	exclude := make([]passkeyCredentialID, 0, len(excluded))
	for _, id := range excluded {
		exclude = append(exclude, passkeyCredentialID{Type: "public-key", ID: id})
	}
	email := deref(current.User.Email)
	return passkeyOptions{
		Challenge:              challenge,
		Timeout:                300000,
		RP:                     passkeyRP{Name: "Sure", ID: s.config.WebAuthn.ID},
		User:                   passkeyUser{Name: email, ID: webauthnID, DisplayName: userDisplayName(current, email)},
		PubKeyCredParams:       params,
		Attestation:            "none",
		AuthenticatorSelection: passkeySelection{ResidentKey: "required", UserVerification: "required"},
		ExcludeCredentials:     exclude,
	}
}

// userDisplayName is User#display_name.
func userDisplayName(current *Current, email string) string {
	names := []string{}
	for _, name := range []*string{current.User.FirstName, current.User.LastName} {
		if name != nil {
			names = append(names, *name)
		}
	}
	if joined := strings.Join(names, " "); !rubyBlank(joined) {
		return joined
	}
	return email
}

// passkeyCreate is Api::V1::PasskeysController#create. What Rails would do
// with the credential is worked out first, without side effects. When Go
// is not sure, the request goes to Rails untouched, unless the rate limit
// or the password stops it before Rails looks at the credential.
func (s *Server) passkeyCreate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	registration, outcome := s.config.WebAuthn.VerifyRegistration(req.params["credential"], req.session[webauthnChallengeKey])
	var record passkeyRecord
	if outcome == webauthn.Verified {
		var ok bool
		if record, ok = newPasskeyRecord(r, req, registration); !ok {
			outcome = webauthn.Unsure
		}
	}
	guards, err := s.preparePasskeyGuards(r.Context(), req, "password-confirm")
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	if outcome == webauthn.Unsure {
		passes, err := guards.wouldPass(r.Context(), s)
		if err != nil {
			internalError(w, r, err)
			return
		}
		if passes {
			s.handWriteToRails(w, r)
			return
		}
	}
	if !s.runPasskeyGuards(w, r, guards) {
		return
	}
	delete(req.session, webauthnChallengeKey)
	if err := s.rewriteRailsSession(w, req.session); err != nil {
		internalError(w, r, err)
		return
	}
	if outcome == webauthn.Failed || !record.valid() {
		writeError(w, http.StatusUnprocessableEntity, msgPasskeyFailure)
		return
	}
	if err := s.savePasskey(r.Context(), req.current, record); err != nil {
		slog.Warn("[Passkeys] Registration failed", "err", err)
		writeError(w, http.StatusUnprocessableEntity, msgPasskeyFailure)
		return
	}
	s.renderPasskeys(w, r, http.StatusCreated)
}

// passkeyGuards are the before_actions of options and create after
// authentication: the action's rate limit (password-check for options,
// password-confirm for create), then confirm_password.
type passkeyGuards struct {
	rateLimitKey string
	password     passwordCheck
}

// preparePasskeyGuards reads what the guards need. A password Go cannot
// check as Rails does is errLeaveToRails, before the counter moves.
func (s *Server) preparePasskeyGuards(ctx context.Context, req *writeRequest, rateLimitName string) (passkeyGuards, error) {
	password, err := s.preparePassword(ctx, req.current.User.ID, req.params["password"])
	if err != nil {
		return passkeyGuards{}, err
	}
	key := railsRateLimitKey("api/v1/passkeys", rateLimitName, req.current.User.ID)
	return passkeyGuards{rateLimitKey: key, password: password}, nil
}

// wouldPass is whether the guards let the request through, without
// counting it.
func (g passkeyGuards) wouldPass(ctx context.Context, s *Server) (bool, error) {
	count, err := s.jobs.PeekCounter(ctx, g.rateLimitKey)
	if err != nil {
		return false, err
	}
	if count+1 > passkeyRateLimit {
		return false, nil
	}
	return g.password.matches()
}

func (s *Server) passkeyGuardsPass(w http.ResponseWriter, r *http.Request, req *writeRequest, rateLimitName string) bool {
	guards, err := s.preparePasskeyGuards(r.Context(), req, rateLimitName)
	if err != nil {
		s.writeFailed(w, r, err)
		return false
	}
	return s.runPasskeyGuards(w, r, guards)
}

// runPasskeyGuards counts the attempt, then checks the password.
func (s *Server) runPasskeyGuards(w http.ResponseWriter, r *http.Request, guards passkeyGuards) bool {
	if s.rateLimited(r.Context(), guards.rateLimitKey, passkeyRateLimit, passkeyRateWindow) {
		writeError(w, http.StatusTooManyRequests, msgPasskeyRateLimited)
		return false
	}
	valid, err := guards.password.matches()
	if err != nil {
		internalError(w, r, err)
		return false
	}
	if !valid {
		writeError(w, http.StatusUnprocessableEntity, msgPasskeyInvalidPassword)
		return false
	}
	return true
}

// passkeyRecord is the WebauthnCredential create! builds, with what its
// audit log entry needs.
type passkeyRecord struct {
	registration webauthn.Registration
	nickname     string
	transports   []string
	remoteIP     string
	userAgent    *string
}

// newPasskeyRecord reads the params as create does. ok is false when Go
// would not read them as Rails does: a name that is neither a string nor
// a boolean, transports given as an object, or request headers the remote
// IP is not computed from as Rails does.
func newPasskeyRecord(r *http.Request, req *writeRequest, registration webauthn.Registration) (passkeyRecord, bool) {
	name, ok := rubyParamToS(req.params["name"])
	if !ok {
		return passkeyRecord{}, false
	}
	transports, ok := passkeyTransports(req.params["credential"])
	if !ok {
		return passkeyRecord{}, false
	}
	remoteIP, ok := railsRemoteIP(r)
	if !ok {
		return passkeyRecord{}, false
	}
	userAgent := railsUserAgent(r)
	nickname := rubyStrip(name)
	if rubyBlank(nickname) {
		nickname = defaultPasskeyName
	}
	return passkeyRecord{
		registration: registration, nickname: nickname, transports: transports,
		remoteIP: remoteIP, userAgent: userAgent,
	}, true
}

// valid is WebauthnCredential's validations that do not need the
// database; credential_id's uniqueness is the unique index's.
func (p passkeyRecord) valid() bool {
	return utf8.RuneCountInString(p.nickname) <= maxPasskeyNameLength && !rubyBlank(p.registration.CredentialID)
}

// rubyParamToS is params[:name].to_s for the values Go spells as Ruby does.
func rubyParamToS(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", true
	case string:
		return v, true
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	}
	return "", false
}

// passkeyTransports is
// Array(params.dig(:credential, :response, :transports)).grep(String).compact_blank.
func passkeyTransports(credential any) ([]string, bool) {
	response, _ := credential.(map[string]any)["response"].(map[string]any)
	var values []any
	switch v := response["transports"].(type) {
	case nil:
	case map[string]any:
		return nil, false
	case []any:
		values = v
	default:
		values = []any{v}
	}
	transports := []string{}
	for _, value := range values {
		if text, ok := value.(string); ok && !rubyBlank(text) {
			transports = append(transports, text)
		}
	}
	return transports, true
}

func (s *Server) savePasskey(ctx context.Context, current *Current, record passkeyRecord) error {
	now := railsNow()
	return s.inTx(ctx, func(q *store.Queries) error {
		id, err := q.InsertPasskey(ctx, store.InsertPasskeyParams{
			UserID:       current.User.ID,
			CredentialID: record.registration.CredentialID,
			PublicKey:    record.registration.PublicKey,
			SignCount:    int64(record.registration.SignCount),
			Nickname:     record.nickname,
			Transports:   record.transports,
			CreatedAt:    pgTimestamp(now),
		})
		if err != nil {
			return fmt.Errorf("insert passkey: %w", err)
		}
		return s.logPasskeyEvent(ctx, q, current, "webauthn_credential_added", id, record.nickname, record.remoteIP, record.userAgent)
	})
}

// logPasskeyEvent is SecurityAuditLog.log_webauthn_credential_added! and
// _removed!, with the user as actor.
func (s *Server) logPasskeyEvent(ctx context.Context, q *store.Queries, current *Current, event, passkeyID, nickname, remoteIP string, userAgent *string) error {
	metadata, err := json.Marshal(map[string]string{"credential_id": passkeyID, "nickname": nickname})
	if err != nil {
		return fmt.Errorf("audit metadata: %w", err)
	}
	email, err := s.encryptOptional(current.User.Email)
	if err != nil {
		return err
	}
	ip, err := s.decryptor.EncryptBinary(remoteIP)
	if err != nil {
		return fmt.Errorf("encrypt ip address: %w", err)
	}
	var agent *string
	if userAgent != nil {
		encrypted, err := s.decryptor.EncryptBinary(*userAgent)
		if err != nil {
			return fmt.Errorf("encrypt user agent: %w", err)
		}
		agent = &encrypted
	}
	userID := current.User.ID
	err = q.InsertPasskeyAuditLog(ctx, store.InsertPasskeyAuditLogParams{
		UserID: &userID, UserEmail: email, EventType: event, IpAddress: &ip, UserAgent: agent,
		Metadata: metadata, CreatedAt: pgTimestamp(railsNow()),
	})
	if err != nil {
		return fmt.Errorf("insert security audit log: %w", err)
	}
	return nil
}

// passkeyDestroy is Api::V1::PasskeysController#destroy. The audit entry is
// written after the passkey is gone; if it fails the passkey stays deleted.
func (s *Server) passkeyDestroy(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	remoteIP, ok := railsRemoteIP(r)
	if !ok {
		s.handWriteToRails(w, r)
		return
	}
	userAgent := railsUserAgent(r)
	id, ok := railsUUID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	ctx := r.Context()
	var deleted store.DeletePasskeyRow
	err := s.inTx(ctx, func(q *store.Queries) error {
		row, err := q.DeletePasskey(ctx, store.DeletePasskeyParams{ID: id, UserID: req.current.User.ID})
		if err != nil {
			return notFoundAs(err, "delete passkey")
		}
		deleted = row
		return nil
	})
	if s.writeFailed(w, r, err) {
		return
	}
	if err := s.logPasskeyEvent(ctx, s.queries, req.current, "webauthn_credential_removed", deleted.ID, deleted.Nickname, remoteIP, userAgent); err != nil {
		slog.Error("[Passkeys] Failed to write audit log for removed passkey", "passkey_id", deleted.ID, "err", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ensureWebauthnID is User#ensure_webauthn_id!.
func (s *Server) ensureWebauthnID(ctx context.Context, userID string) (string, error) {
	var webauthnID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		current, err := q.LockUserWebauthnID(ctx, userID)
		if err != nil {
			return fmt.Errorf("lock user: %w", err)
		}
		if current != nil && !rubyBlank(*current) {
			webauthnID = *current
			return nil
		}
		if webauthnID, err = randomBase64URL(64); err != nil {
			return err
		}
		err = q.SetUserWebauthnID(ctx, store.SetUserWebauthnIDParams{ID: userID, WebauthnID: &webauthnID, UpdatedAt: pgTimestamp(railsNow())})
		if err != nil {
			return fmt.Errorf("set webauthn id: %w", err)
		}
		return nil
	})
	return webauthnID, err
}

// passwordCheck is has_secure_password's authenticate with
// params[:password].to_s, read before the rate limit counts the attempt.
type passwordCheck struct {
	password string
	digest   *string
}

// preparePassword reads the password param and the user's digest. A param
// Go cannot spell as Ruby would, or a digest the bcrypt gem might read
// differently, is errLeaveToRails.
func (s *Server) preparePassword(ctx context.Context, userID string, param any) (passwordCheck, error) {
	password, ok := rubyParamToS(param)
	if !ok {
		return passwordCheck{}, errLeaveToRails
	}
	digest, err := s.queries.GetUserPasswordDigest(ctx, userID)
	if err != nil {
		return passwordCheck{}, fmt.Errorf("load password digest: %w", err)
	}
	if digest != nil && !rubyBlank(*digest) && !railsBcryptDigest.MatchString(*digest) {
		return passwordCheck{}, errLeaveToRails
	}
	return passwordCheck{password: password, digest: digest}, nil
}

// matches is authenticate: false without a digest; the bcrypt gem reads
// only the first 72 bytes of the password.
func (p passwordCheck) matches() (bool, error) {
	if p.digest == nil || rubyBlank(*p.digest) {
		return false, nil
	}
	password := p.password
	if len(password) > bcryptMaxPasswordSize {
		password = password[:bcryptMaxPasswordSize]
	}
	err := bcrypt.CompareHashAndPassword([]byte(*p.digest), []byte(password))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, bcrypt.ErrMismatchedHashAndPassword):
		return false, nil
	}
	return false, fmt.Errorf("compare password: %w", err)
}

func randomBase64URL(size int) (string, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return "", fmt.Errorf("random bytes: %w", err)
	}
	return webauthn.EncodeBase64URL(data), nil
}
