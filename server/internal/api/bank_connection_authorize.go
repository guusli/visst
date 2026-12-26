package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/store"
)

const (
	msgBankNotConnected      = "The bank couldn't be reached. %s"
	msgBankCallbackNotKnown  = "Enable Banking doesn't know this server. Add %s as a redirect URL for your application there."
	msgNoBank                = "Choose a bank first."
	oauthStatesSessionKey    = "enable_banking_oauth_states"
	maxPendingOAuthStates    = 5
	newFrontendStatePrefix   = "next-"
	bankConnectionLanguage   = "en"
	enableBankingCallbackURL = "/enable_banking_items/callback"
)

// BankAuthorization::TRUSTED_ENABLE_BANKING_HOSTS
var trustedEnableBankingHosts = []string{"enablebanking.com", "api.enablebanking.com", "auth.enablebanking.com"}

// writeBankError is the controller's rescue_from for EnableBankingError.
func writeBankError(w http.ResponseWriter, r *http.Request, ebErr *enablebanking.Error) {
	slog.Error("Enable Banking API error", "err", ebErr.Message)
	message := fmt.Sprintf(msgBankNotConnected, ebErr.Message)
	if strings.Contains(ebErr.Message, "REDIRECT_URI_NOT_ALLOWED") {
		base, err := railsBaseURL(r)
		if err != nil {
			internalError(w, r, err)
			return
		}
		message = fmt.Sprintf(msgBankCallbackNotKnown, base+enableBankingCallbackURL)
	}
	writeError(w, http.StatusUnprocessableEntity, message)
}

// bankWriteFailed is writeFailed with the Enable Banking errors.
func (s *Server) bankWriteFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	var ebErr *enablebanking.Error
	if errors.As(err, &ebErr) {
		writeBankError(w, r, ebErr)
		return true
	}
	if errors.Is(err, enablebanking.ErrUnparsedBody) {
		writeUnhandledException(w, r, err)
		return true
	}
	return s.writeFailed(w, r, err)
}

// writeUnhandledException answers as Rails' public exceptions app does for an
// exception no rescue_from handles: its JSON 500, and no session cookie, as
// the session is never committed.
func writeUnhandledException(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed as Rails does", "method", r.Method, "path", r.URL.Path, "err", err)
	w.Header().Del("Set-Cookie")
	writeJSON(w, http.StatusInternalServerError, struct {
		Status int    `json:"status"`
		Error  string `json:"error"`
	}{http.StatusInternalServerError, "Internal Server Error"})
}

// listBanks is BankConnectionsController#banks: the ASPSPs of a country,
// beta ones last.
func (s *Server) listBanks(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if !requireAdmin(w, r) {
		return
	}
	if (r.Header.Get("Forwarded") != "" || strings.Contains(r.URL.Path, ".")) && s.passToRails(w, r) {
		return
	}
	ctx := r.Context()
	connection, err := s.bankConnectionByID(ctx, s.queries, current, r.PathValue("id"))
	if errors.Is(err, errRecordNotFound) {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	provider, err := s.bankProvider(connection)
	if (errors.Is(err, errLeaveToRails) || (err == nil && provider == nil)) && s.passToRails(w, r) {
		return
	}
	if err != nil || provider == nil {
		internalError(w, r, fmt.Errorf("bank provider: %w", err))
		return
	}
	query := r.URL.Query()["country"]
	var country any
	if len(query) > 0 {
		country = query[len(query)-1]
	}
	code, err := countryParam(country)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	answer, err := provider.ASPSPs(ctx, code)
	if s.bankWriteFailed(w, r, err) {
		return
	}
	banks, err := banksJSON(answer)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"banks": banks})
}

type bankJSON struct {
	Name    any  `json:"name"`
	BIC     any  `json:"bic"`
	LogoURL any  `json:"logo_url"`
	Beta    bool `json:"beta"`
	sortKey string
}

func banksJSON(answer any) ([]bankJSON, error) {
	response, ok := answer.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("aspsps answer is %T", answer)
	}
	list, err := rubyArray(response["aspsps"])
	if err != nil {
		return nil, err
	}
	banks := make([]bankJSON, 0, len(list))
	for _, item := range list {
		bank, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("aspsp is %T", item)
		}
		name, err := jsonToS(bank["name"])
		if err != nil {
			return nil, err
		}
		banks = append(banks, bankJSON{
			Name: bank["name"], BIC: jsonPresence(bank["bic"]), LogoURL: jsonPresence(bank["logo"]),
			Beta: rubyTruthy(bank["beta"]), sortKey: strings.ToLower(name),
		})
	}
	sort.SliceStable(banks, func(i, j int) bool {
		if banks[i].Beta != banks[j].Beta {
			return !banks[i].Beta
		}
		return banks[i].sortKey < banks[j].sortKey
	})
	return banks, nil
}

// rubyArray is Kernel#Array on a JSON value: nil is empty, a list is
// itself, anything else one item. A hash (pairs in Ruby) is not read.
func rubyArray(value any) ([]any, error) {
	switch v := value.(type) {
	case nil:
		return []any{}, nil
	case []any:
		return v, nil
	case map[string]any:
		return nil, fmt.Errorf("Array() of a hash is not read by Go")
	}
	return []any{value}, nil
}

func rubyTruthy(value any) bool {
	return value != nil && value != false
}

// jsonPresence is Object#presence on a JSON value.
func jsonPresence(value any) any {
	if !paramPresent(value) {
		return nil
	}
	return value
}

// jsonToS is #to_s of a JSON value Go spells as Ruby does.
func jsonToS(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case bool:
		return strconv.FormatBool(v), nil
	case json.Number:
		text := rubyNumberToS(v.String())
		if strings.HasPrefix(text, "\x00") {
			return "", fmt.Errorf("number %s: %w", v, errLeaveToRails)
		}
		return text, nil
	}
	return "", fmt.Errorf("to_s of %T is not spelled by Go", value)
}

// authorizeBankConnection is BankConnectionsController#authorize: with a
// bank it connects that bank, without one it renews access to the bank
// already connected.
func (s *Server) authorizeBankConnection(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if !requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	connection, err := s.bankConnectionByID(ctx, s.queries, req.current, r.PathValue("id"))
	if s.writeFailed(w, r, err) {
		return
	}
	flow, err := s.newBankAuthorization(r, req, connection)
	if s.writeFailed(w, r, err) {
		return
	}
	var redirect any
	if req.params.has("bank") {
		redirect, err = flow.connectBank(ctx)
	} else {
		redirect, err = flow.renewAccess(ctx)
	}
	if flow.sessionChanged {
		if err := s.rewriteRailsSession(w, req.session); err != nil {
			internalError(w, r, err)
			return
		}
	}
	if s.bankWriteFailed(w, r, err) {
		return
	}
	if !trustedProviderURL(redirect) {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf(msgBankNotConnected, ""))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": redirect})
}

// bankAuthorization is one authorize request: the connection, its
// credentials and what the request brings (address, session states).
type bankAuthorization struct {
	s           *Server
	req         *writeRequest
	connection  bankConnection
	provider    *enablebanking.Provider
	remoteIP    string
	callbackURL string
	// certificate is the stored client_certificate a new connection gets:
	// Rails encrypts the same key deterministically to the same value.
	certificate    *string
	plainKey       string
	states         []oauthState
	sessionChanged bool
}

type oauthState struct {
	state string
	item  any
}

// newBankAuthorization reads everything the flow needs before it writes,
// and leaves to Rails what Go would not do as it does.
func (s *Server) newBankAuthorization(r *http.Request, req *writeRequest, connection bankConnection) (*bankAuthorization, error) {
	if s.config.EnableBanking == nil {
		return nil, errLeaveToRails
	}
	flow := &bankAuthorization{s: s, req: req, connection: connection}
	provider, plainKey, err := s.bankCredentials(connection)
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, fmt.Errorf("bank connection without credentials: %w", errLeaveToRails)
	}
	flow.provider, flow.plainKey = provider, plainKey
	ip, ok := railsRemoteIP(r)
	if !ok {
		return nil, errLeaveToRails
	}
	flow.remoteIP = ip
	base, err := railsBaseURL(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errLeaveToRails, err)
	}
	flow.callbackURL = base + enableBankingCallbackURL
	if req.params.has("bank") && connection.hasSession() {
		certificate, err := s.copiedCertificate(connection, plainKey)
		if err != nil {
			return nil, err
		}
		flow.certificate = certificate
	}
	states, err := s.pendingOAuthStates(r, req.session)
	if err != nil {
		return nil, err
	}
	flow.states = states
	return flow, nil
}

// bankCredentials is the provider of a connection whose application id and
// key are set, whatever its country, with the key in plain text.
func (s *Server) bankCredentials(c bankConnection) (*enablebanking.Provider, string, error) {
	if !present(c.ApplicationID) || !present(c.ClientCertificate) {
		return nil, "", nil
	}
	withCountry := c
	withCountry.CountryCode = ptr("XX")
	provider, err := s.bankProvider(withCountry)
	if err != nil {
		return nil, "", err
	}
	plain, err := s.decryptor.Decrypt(*c.ClientCertificate)
	if err != nil {
		return nil, "", fmt.Errorf("bank connection %s key: %w", c.ID, err)
	}
	return provider, plain, nil
}

// copiedCertificate is the client_certificate Rails writes for a key
// copied to a new connection: the deterministic encryption of the key,
// which is the stored value when Rails wrote it so. A key stored otherwise
// (in plain text, or under random encryption) and long enough to be
// compressed is left to Rails.
func (s *Server) copiedCertificate(c bankConnection, plain string) (*string, error) {
	_, deterministic, err := s.decryptor.DecryptMode(*c.ClientCertificate)
	if err != nil {
		return nil, err
	}
	if deterministic && *c.ClientCertificate != plain {
		return c.ClientCertificate, nil
	}
	encrypted, err := s.decryptor.Encrypt(plain, true)
	if err != nil {
		return nil, fmt.Errorf("copy key: %w: %w", errLeaveToRails, err)
	}
	return &encrypted, nil
}

// connectBank is BankConnectionsController#connect_bank and
// BankAuthorization#start_bank_authorization.
func (f *bankAuthorization) connectBank(ctx context.Context) (any, error) {
	params := f.req.params
	if !f.connection.hasSession() {
		country, err := countryParam(params["country"])
		if err != nil {
			return nil, err
		}
		changed := f.connection
		changed.CountryCode = &country
		if err := f.save(ctx, f.connection, changed); err != nil {
			return nil, err
		}
		f.connection = changed
	}
	bank, err := requiredText(params, "bank")
	if err != nil {
		return nil, err
	}
	country, err := countryParam(params["country"])
	if err != nil {
		return nil, err
	}
	target, supersede, err := f.targetConnection(ctx, bank, country)
	if err != nil {
		return nil, err
	}
	target, err = f.rememberPsuIP(ctx, target)
	if err != nil {
		return nil, err
	}
	return f.withOAuthState(target, supersede, func(state string) (any, error) {
		return f.beginAuthorization(ctx, target, bank, "personal", state)
	})
}

// renewAccess is BankConnectionsController#renew_access.
func (f *bankAuthorization) renewAccess(ctx context.Context) (any, error) {
	if !present(f.connection.AspspName) {
		return nil, unprocessableError(msgNoBank)
	}
	return f.withOAuthState(f.connection, false, func(state string) (any, error) {
		return f.beginAuthorization(ctx, f.connection, "", "", state)
	})
}

func (f *bankAuthorization) save(ctx context.Context, before, after bankConnection) error {
	return f.s.inTx(ctx, func(q *store.Queries) error {
		return saveBankConnection(ctx, q, before, after, railsNow())
	})
}

// targetConnection is the connection the bank is connected on: this one
// when it has no session yet, else an earlier attempt at the bank from
// this browser session, else a new connection with the same credentials.
func (f *bankAuthorization) targetConnection(ctx context.Context, bank, country string) (bankConnection, bool, error) {
	if !f.connection.hasSession() {
		return f.connection, false, nil
	}
	pending, found, err := f.pendingConnection(ctx, bank, country)
	if err != nil || found {
		return pending, found, err
	}
	if !present(f.connection.ApplicationID) {
		return bankConnection{}, false, recordInvalid([]string{"Application can't be blank"})
	}
	id, err := f.s.queries.InsertBankConnection(ctx, store.InsertBankConnectionParams{
		FamilyID: f.req.current.Family.ID, AspspName: &bank, CountryCode: &country,
		ApplicationID: f.connection.ApplicationID, ClientCertificate: f.certificate, Now: pgTimestamp(railsNow()),
	})
	if err != nil {
		return bankConnection{}, false, fmt.Errorf("create bank connection: %w", err)
	}
	created, err := f.s.bankConnectionByID(ctx, f.s.queries, f.req.current, id)
	return created, false, err
}

// pendingConnection is BankAuthorization#pending_connection_for.
func (f *bankAuthorization) pendingConnection(ctx context.Context, bank, country string) (bankConnection, bool, error) {
	ids := []string{}
	for _, state := range f.states {
		if text, ok := state.item.(string); ok {
			if id, ok := railsUUID(text); ok {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return bankConnection{}, false, nil
	}
	id, err := f.s.queries.PendingBankConnection(ctx, store.PendingBankConnectionParams{
		FamilyID: f.req.current.Family.ID, Ids: ids, AspspName: &bank, ApplicationID: f.connection.ApplicationID,
		CountryCode: &country, ClientCertificate: f.certificate, PlainCertificate: &f.plainKey,
	})
	if err != nil {
		if errors.Is(notFoundAs(err, ""), errRecordNotFound) {
			return bankConnection{}, false, nil
		}
		return bankConnection{}, false, fmt.Errorf("find pending bank connection: %w", err)
	}
	pending, err := f.s.bankConnectionByID(ctx, f.s.queries, f.req.current, id)
	return pending, err == nil, err
}

// rememberPsuIP is target_item.update(last_psu_ip: request.remote_ip): an
// invalid connection is left as it is.
func (f *bankAuthorization) rememberPsuIP(ctx context.Context, target bankConnection) (bankConnection, error) {
	current, err := f.s.decryptOptional(target.LastPsuIp)
	if err != nil {
		return target, err
	}
	if current != nil && *current == f.remoteIP {
		return target, nil
	}
	if validateBankConnection(target) != nil {
		return target, nil
	}
	encrypted, err := f.s.decryptor.EncryptBinary(f.remoteIP)
	if err != nil {
		return target, fmt.Errorf("encrypt psu ip: %w", err)
	}
	changed := target
	changed.LastPsuIp = &encrypted
	return changed, f.save(ctx, target, changed)
}

// withOAuthState is BankAuthorization#with_oauth_state_for: a new state
// for the flow, kept in the session once the flow got a trusted URL, or
// when the connection has no state yet; a reused connection then keeps
// only its newest flow.
func (f *bankAuthorization) withOAuthState(target bankConnection, supersede bool, start func(string) (any, error)) (any, error) {
	state, err := newOAuthState()
	if err != nil {
		return nil, err
	}
	redirect, startErr := start(state)
	started := startErr == nil && trustedProviderURL(redirect)
	if !started && f.hasStateFor(target.ID) {
		return redirect, startErr
	}
	kept := []oauthState{}
	for _, pending := range f.states {
		if started && supersede && pending.item == any(target.ID) {
			continue
		}
		if pending.state != state {
			kept = append(kept, pending)
		}
	}
	kept = append(kept, oauthState{state: state, item: target.ID})
	if len(kept) > maxPendingOAuthStates {
		kept = kept[len(kept)-maxPendingOAuthStates:]
	}
	encoded, err := encodeOAuthStates(kept)
	if err != nil {
		return nil, err
	}
	f.req.session[oauthStatesSessionKey] = encoded
	f.sessionChanged = true
	return redirect, startErr
}

func (f *bankAuthorization) hasStateFor(id string) bool {
	for _, pending := range f.states {
		if pending.item == any(id) {
			return true
		}
	}
	return false
}

// newOAuthState is NEW_FRONTEND_STATE_PREFIX + SecureRandom.urlsafe_base64(32).
func newOAuthState() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("oauth state: %w", err)
	}
	return newFrontendStatePrefix + base64.RawURLEncoding.EncodeToString(random), nil
}

// pendingOAuthStates is BankAuthorization#pending_oauth_states, in the
// order Rails keeps them (newest last), read from the session cookie.
func (s *Server) pendingOAuthStates(r *http.Request, session map[string]any) ([]oauthState, error) {
	if _, ok := session[oauthStatesSessionKey].(map[string]any); !ok {
		return nil, nil
	}
	cookie, err := r.Cookie(railsSessionCookie)
	if err != nil {
		return nil, nil
	}
	raw, err := s.cookies.DecryptCookie(railsSessionCookie, cookie.Value)
	if err != nil {
		return nil, nil
	}
	return orderedOAuthStates(raw)
}

// orderedOAuthStates reads the states object of a session's JSON with its
// keys in order; a repeated key keeps its first place and its last value,
// as Ruby's JSON.parse does.
func orderedOAuthStates(raw []byte) ([]oauthState, error) {
	var session map[string]json.RawMessage
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, fmt.Errorf("session: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(session[oauthStatesSessionKey]))
	decoder.UseNumber()
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("oauth states: %w", err)
	}
	states := []oauthState{}
	index := map[string]int{}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("oauth states: %w", err)
		}
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("oauth states: %w", err)
		}
		name, _ := key.(string)
		if i, ok := index[name]; ok {
			states[i].item = value
			continue
		}
		index[name] = len(states)
		states = append(states, oauthState{state: name, item: value})
	}
	return states, nil
}

func encodeOAuthStates(states []oauthState) (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, state := range states {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(state.state)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(state.item)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(value)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// trustedProviderURL is SafeProviderRedirect#trusted_provider_url?: https
// on a trusted host or a subdomain of one.
func trustedProviderURL(value any) bool {
	text, err := jsonToS(value)
	if err != nil {
		return false
	}
	parsed, ok := rubyURIParse(text)
	if !ok || parsed.Scheme != "https" || parsed.Host == "" {
		return false
	}
	for _, host := range trustedEnableBankingHosts {
		if parsed.Host == host || strings.HasSuffix(parsed.Host, "."+host) {
			return true
		}
	}
	return false
}

// rubyURI accepts what URI.parse (RFC 3986) accepts for an absolute
// http(s) URL with a plain host name.
var rubyURI = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*)://(?:[A-Za-z0-9\-._~!$&'()*+,;=:%]*@)?([A-Za-z0-9\-._~!$&'()*+,;=%]*)(?::[0-9]*)?(?:/[A-Za-z0-9\-._~!$&'()*+,;=:@%/]*)?(?:\?[A-Za-z0-9\-._~!$&'()*+,;=:@%/?]*)?(?:#[A-Za-z0-9\-._~!$&'()*+,;=:@%/?]*)?$`)

type rubyURL struct{ Scheme, Host string }

// rubyURIParse is URI.parse(url).scheme and .host for the URLs whose host
// is a registered name; host is lowercased by neither.
func rubyURIParse(text string) (rubyURL, bool) {
	match := rubyURI.FindStringSubmatch(text)
	if match == nil {
		return rubyURL{}, false
	}
	if _, err := url.Parse(text); err != nil {
		return rubyURL{}, false
	}
	return rubyURL{Scheme: strings.ToLower(match[1]), Host: match[2]}, true
}

// beginAuthorization is EnableBankingItem#begin_authorization! and
// #start_authorization: the ASPSP's metadata again, the auth method, then
// POST /auth.
func (f *bankAuthorization) beginAuthorization(ctx context.Context, target bankConnection, bank, psuType, state string) (any, error) {
	name := bank
	if rubyBlank(name) {
		name = deref(target.AspspName)
	}
	if rubyBlank(name) {
		return nil, errors.New("No bank selected for this connection")
	}
	if rubyBlank(psuType) {
		psuType = "personal"
		if target.PsuType != nil {
			psuType = *target.PsuType
		}
	}
	if !present(target.CountryCode) {
		return nil, errors.New("Enable Banking provider is not configured")
	}
	aspsp, err := f.aspspData(ctx, target, name)
	if err != nil {
		return nil, err
	}
	validated, method, target, err := f.storeASPSPMetadata(ctx, target, psuType, aspsp)
	if err != nil {
		return nil, err
	}
	started, err := f.provider.StartAuthorization(ctx, enablebanking.Authorization{
		ASPSPName: name, ASPSPCountry: target.CountryCode, RedirectURL: f.callbackURL, State: state,
		PSUType: &validated, MaximumConsentValidity: int64Pointer(target.AspspMaximumConsentValidity),
		Language: bankConnectionLanguage, AuthMethod: method.name,
		ConsentDays: f.s.config.EnableBankingConsentDays, Location: f.req.current.Location,
	})
	if err != nil {
		return nil, err
	}
	authorizationID, err := optionalJSONString(started.Response["authorization_id"])
	if err != nil {
		return nil, err
	}
	changed := target
	changed.AuthorizationID = authorizationID
	changed.AspspName = &name
	changed.RequestedConsentValidUntil = pgtype.Timestamp{Time: started.ValidUntil.UTC(), Valid: true}
	if !rubyBlank(validated) {
		changed.PsuType = &validated
	}
	if err := f.save(ctx, target, changed); err != nil {
		return nil, err
	}
	return started.Response["url"], nil
}

func int64Pointer(value *int32) *int64 {
	if value == nil {
		return nil
	}
	widened := int64(*value)
	return &widened
}

// optionalJSONString is a JSON value cast to a string column.
func optionalJSONString(value any) (*string, error) {
	switch v := value.(type) {
	case nil:
		return nil, nil
	case bool:
		if v {
			return ptr("t"), nil
		}
		return ptr("f"), nil
	}
	text, err := jsonToS(value)
	if err != nil {
		return nil, err
	}
	return &text, nil
}

// aspspData is EnableBankingItem#fetch_aspsp_data: the ASPSP of that name
// in its country's list, or nil when Enable Banking fails.
func (f *bankAuthorization) aspspData(ctx context.Context, target bankConnection, name string) (map[string]any, error) {
	answer, err := f.provider.ASPSPs(ctx, *target.CountryCode)
	var ebErr *enablebanking.Error
	if errors.As(err, &ebErr) {
		slog.Warn("could not fetch ASPSP metadata", "item", target.ID, "aspsp", name, "err", ebErr.Message)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	response, ok := answer.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("aspsps answer is %T", answer)
	}
	list := response["aspsps"]
	if !rubyTruthy(list) {
		return nil, nil
	}
	items, ok := list.([]any)
	if !ok {
		return nil, fmt.Errorf("aspsps is %T", list)
	}
	for _, item := range items {
		aspsp, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("aspsp is %T", item)
		}
		if aspsp["name"] == any(name) {
			return aspsp, nil
		}
	}
	return nil, nil
}

type authMethod struct{ name, approach any }

// storeASPSPMetadata is the first half of start_authorization: the PSU type
// the ASPSP takes, its best auth method, and its metadata saved.
func (f *bankAuthorization) storeASPSPMetadata(ctx context.Context, target bankConnection, psuType string, aspsp map[string]any) (string, authMethod, bankConnection, error) {
	if len(aspsp) == 0 {
		return psuType, authMethod{}, target, nil
	}
	types, err := rubyStrings(aspsp["psu_types"])
	if err != nil {
		return "", authMethod{}, target, err
	}
	validated := psuType
	if rubyBlank(psuType) || !containsString(types, psuType) {
		if len(types) > 0 {
			validated = types[0]
		}
	}
	method, err := selectAuthMethod(aspsp, validated)
	if err != nil {
		return "", authMethod{}, target, err
	}
	changed, err := withASPSPMetadata(target, aspsp, types, method)
	if err != nil {
		return "", authMethod{}, target, err
	}
	if err := f.save(ctx, target, changed); err != nil {
		return "", authMethod{}, target, err
	}
	return validated, method, changed, nil
}

func withASPSPMetadata(target bankConnection, aspsp map[string]any, types []string, method authMethod) (bankConnection, error) {
	changed := target
	headers := aspsp["required_psu_headers"]
	if !rubyTruthy(headers) {
		headers = []any{}
	}
	encodedHeaders, err := json.Marshal(headers)
	if err != nil {
		return target, err
	}
	encodedTypes, err := json.Marshal(types)
	if err != nil {
		return target, err
	}
	maximum, err := castInteger(aspsp["maximum_consent_validity"])
	if err != nil {
		return target, err
	}
	approach, err := optionalJSONString(method.approach)
	if err != nil {
		return target, err
	}
	changed.AspspRequiredPsuHeaders, changed.AspspPsuTypes = encodedHeaders, encodedTypes
	changed.AspspMaximumConsentValidity, changed.AspspAuthApproach = maximum, approach
	return changed, nil
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// rubyStrings is Array(value).map(&:to_s).
func rubyStrings(value any) ([]string, error) {
	items, err := rubyArray(value)
	if err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(items))
	for _, item := range items {
		text, err := jsonToS(item)
		if err != nil {
			return nil, err
		}
		texts = append(texts, text)
	}
	return texts, nil
}

// authApproachPriority is EnableBankingItem::AUTH_APPROACH_PRIORITY.
var authApproachPriority = map[string]int{"REDIRECT": 0, "DECOUPLED": 1, "EMBEDDED": 2}

// selectAuthMethod is EnableBankingItem#select_auth_method.
func selectAuthMethod(aspsp map[string]any, psuType string) (authMethod, error) {
	items, err := rubyArray(aspsp["auth_methods"])
	if err != nil {
		return authMethod{}, err
	}
	methods := []map[string]any{}
	for _, item := range items {
		method, ok := item.(map[string]any)
		if !ok {
			return authMethod{}, fmt.Errorf("auth method is %T", item)
		}
		if !railsBooleanTrue(method["hidden_method"]) {
			methods = append(methods, method)
		}
	}
	if len(methods) == 0 {
		return authMethod{}, nil
	}
	candidates := []map[string]any{}
	for _, method := range methods {
		if !paramPresent(method["psu_type"]) {
			candidates = append(candidates, method)
			continue
		}
		text, err := jsonToS(method["psu_type"])
		if err != nil {
			return authMethod{}, err
		}
		if text == psuType {
			candidates = append(candidates, method)
		}
	}
	if len(candidates) == 0 {
		candidates = methods
	}
	best, bestPriority := candidates[0], math.MaxInt
	for _, method := range candidates {
		approach, err := jsonToS(method["approach"])
		if err != nil {
			return authMethod{}, err
		}
		priority, ok := authApproachPriority[approach]
		if !ok {
			priority = 99
		}
		if priority < bestPriority {
			best, bestPriority = method, priority
		}
	}
	return authMethod{name: best["name"], approach: best["approach"]}, nil
}

// railsBooleanTrue is ActiveModel::Type::Boolean#cast being true.
func railsBooleanTrue(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		switch v {
		case "", "0", "f", "F", "false", "FALSE", "off", "OFF":
			return false
		}
		return true
	case json.Number:
		parsed, ok := new(big.Float).SetString(v.String())
		return !ok || parsed.Sign() != 0
	}
	return true
}

var numericString = regexp.MustCompile(`^\s*[+-]?\d`)

// castInteger is ActiveModel's integer cast of a JSON value for a 4-byte
// column. Out of range Rails raises an error the API does not rescue.
func castInteger(value any) (*int32, error) {
	var number float64
	switch v := value.(type) {
	case nil:
		return nil, nil
	case bool:
		if v {
			return ptr(int32(1)), nil
		}
		return ptr(int32(0)), nil
	case json.Number:
		parsed, err := strconv.ParseFloat(v.String(), 64)
		if err != nil {
			return nil, fmt.Errorf("integer %s: %w", v, err)
		}
		number = parsed
	case string:
		if !numericString.MatchString(v) {
			return nil, nil
		}
		digits := regexp.MustCompile(`^\s*[+-]?\d+`).FindString(v)
		parsed, err := strconv.ParseFloat(strings.TrimSpace(digits), 64)
		if err != nil {
			return nil, fmt.Errorf("integer %q: %w", v, err)
		}
		number = parsed
	default:
		return nil, fmt.Errorf("integer cast of %T", value)
	}
	truncated := math.Trunc(number)
	if truncated < math.MinInt32 || truncated > math.MaxInt32 {
		return nil, fmt.Errorf("%v is out of range for an integer column", value)
	}
	return ptr(int32(truncated)), nil
}
