package api

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

const (
	msgInvalidBankKey   = "That isn't a valid private key. Paste the whole file, including the BEGIN and END lines."
	msgCredentialsInUse = "Remove this connection before changing its application or country."
	msgPsuTypeInvalid   = "Psu type must be one of the ASPSP supported types"
)

// bankConnection is an EnableBankingItem as a write loaded it, with its
// session id decrypted.
type bankConnection struct {
	store.GetBankConnectionRow
	session *string
}

func (c bankConnection) hasSession() bool { return c.session != nil && !rubyBlank(*c.session) }

// bankConnectionByID is BankConnectionsController#connection:
// Current.family.enable_banking_items.active.find(params[:id]).
func (s *Server) bankConnectionByID(ctx context.Context, q *store.Queries, current *Current, id string) (bankConnection, error) {
	uuid, ok := railsUUID(id)
	if !ok {
		return bankConnection{}, errRecordNotFound
	}
	row, err := q.GetBankConnection(ctx, store.GetBankConnectionParams{ID: uuid, FamilyID: current.Family.ID})
	if err != nil {
		return bankConnection{}, notFoundAs(err, "load bank connection")
	}
	session, err := s.decryptOptional(row.SessionID)
	if err != nil {
		return bankConnection{}, fmt.Errorf("bank connection %s session: %w", row.ID, err)
	}
	return bankConnection{GetBankConnectionRow: row, session: session}, nil
}

// validateBankConnection runs EnableBankingItem's validations on update.
func validateBankConnection(c bankConnection) error {
	messages := []string{}
	if c.Name == nil || rubyBlank(*c.Name) {
		messages = append(messages, "Name can't be blank")
	}
	if c.CountryCode == nil || rubyBlank(*c.CountryCode) {
		messages = append(messages, "Country code can't be blank")
	}
	if c.ApplicationID == nil || rubyBlank(*c.ApplicationID) {
		messages = append(messages, "Application can't be blank")
	}
	invalid, err := psuTypeNotOffered(c.PsuType, c.AspspPsuTypes)
	if err != nil {
		return err
	}
	if invalid {
		messages = append(messages, msgPsuTypeInvalid)
	}
	if len(messages) > 0 {
		return recordInvalid(messages)
	}
	return nil
}

// psuTypeNotOffered is psu_type_in_aspsp_types: a PSU type the ASPSP's
// stored list does not include.
func psuTypeNotOffered(psuType *string, stored []byte) (bool, error) {
	if psuType == nil || rubyBlank(*psuType) {
		return false, nil
	}
	types, err := decodeJSONValue(stored)
	if err != nil {
		return false, err
	}
	switch v := types.(type) {
	case nil:
		return false, nil
	case []any:
		if len(v) == 0 {
			return false, nil
		}
		return !slices.Contains(v, any(*psuType)), nil
	case string:
		if rubyBlank(v) {
			return false, nil
		}
		return !bytes.Contains([]byte(v), []byte(*psuType)), nil
	}
	return false, fmt.Errorf("aspsp_psu_types %s: %w", stored, errLeaveToRails)
}

func decodeJSONValue(raw []byte) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode json column: %w", err)
	}
	return value, nil
}

// saveBankConnection is update! of a bank connection: the validations, then
// the row only when a column changed.
func saveBankConnection(ctx context.Context, q *store.Queries, before, after bankConnection, now time.Time) error {
	if err := validateBankConnection(after); err != nil {
		return err
	}
	if sameBankConnection(before, after) {
		return nil
	}
	err := q.SaveBankConnection(ctx, store.SaveBankConnectionParams{
		ID: after.ID, CountryCode: after.CountryCode, ClientCertificate: after.ClientCertificate, ApplicationID: after.ApplicationID, SessionID: after.SessionID,
		SessionExpiresAt: after.SessionExpiresAt, AspspName: after.AspspName, PsuType: after.PsuType,
		AspspPsuTypes: after.AspspPsuTypes, AspspMaximumConsentValidity: after.AspspMaximumConsentValidity,
		AspspRequiredPsuHeaders: after.AspspRequiredPsuHeaders, AspspAuthApproach: after.AspspAuthApproach,
		AuthorizationID: after.AuthorizationID, RequestedConsentValidUntil: after.RequestedConsentValidUntil,
		SyncStartDate: after.SyncStartDate, PendingAccountSetup: after.PendingAccountSetup,
		LastPsuIp: after.LastPsuIp, Now: pgTimestamp(now),
	})
	if err != nil {
		return fmt.Errorf("save bank connection: %w", err)
	}
	return nil
}

// sameBankConnection compares what Rails' dirty tracking compares: the
// values, so an encrypted column whose plaintext stays is unchanged.
func sameBankConnection(a, b bankConnection) bool {
	return equalText(a.CountryCode, b.CountryCode) && equalText(a.ApplicationID, b.ApplicationID) &&
		equalText(a.ClientCertificate, b.ClientCertificate) &&
		equalText(a.session, b.session) && a.SessionExpiresAt == b.SessionExpiresAt &&
		equalText(a.AspspName, b.AspspName) && equalText(a.PsuType, b.PsuType) &&
		sameJSON(a.AspspPsuTypes, b.AspspPsuTypes) && sameJSON(a.AspspRequiredPsuHeaders, b.AspspRequiredPsuHeaders) &&
		equalInt32(a.AspspMaximumConsentValidity, b.AspspMaximumConsentValidity) &&
		equalText(a.AspspAuthApproach, b.AspspAuthApproach) && equalText(a.AuthorizationID, b.AuthorizationID) &&
		a.RequestedConsentValidUntil == b.RequestedConsentValidUntil && samePgDate(a.SyncStartDate, b.SyncStartDate) &&
		equalBool(a.PendingAccountSetup, b.PendingAccountSetup) && equalText(a.LastPsuIp, b.LastPsuIp)
}

func sameJSON(a, b []byte) bool {
	x, errA := decodeJSONValue(a)
	y, errB := decodeJSONValue(b)
	if errA != nil || errB != nil {
		return bytes.Equal(a, b)
	}
	encodedA, errA := json.Marshal(x)
	encodedB, errB := json.Marshal(y)
	return errA == nil && errB == nil && bytes.Equal(encodedA, encodedB)
}

func equalInt32(a, b *int32) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func equalBool(a, b *bool) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func present(value *string) bool { return value != nil && !rubyBlank(*value) }

// bankProvider is enable_banking_provider: nil without credentials
// (credentials_configured?). A key
// Go does not read as OpenSSL does is errLeaveToRails, which callers check
// before they write anything.
func (s *Server) bankProvider(c bankConnection) (*enablebanking.Provider, error) {
	if !present(c.ApplicationID) || !present(c.ClientCertificate) || !present(c.CountryCode) {
		return nil, nil
	}
	plain, err := s.decryptor.Decrypt(*c.ClientCertificate)
	if err != nil {
		return nil, fmt.Errorf("bank connection %s key: %w", c.ID, err)
	}
	key, err := enablebanking.ParsePrivateKey(plain)
	if errors.Is(err, enablebanking.ErrUnreadableKey) {
		return nil, fmt.Errorf("bank connection %s: %w: %w", c.ID, errLeaveToRails, err)
	}
	if err != nil {
		return nil, err
	}
	return s.providerFor(*c.ApplicationID, key), nil
}

func (s *Server) providerFor(applicationID string, key *rsa.PrivateKey) *enablebanking.Provider {
	return s.config.EnableBanking.Provider(applicationID, key)
}

// countryParam is BankConnectionsController#country_param.
func countryParam(value any) (string, error) {
	country, ok := value.(string)
	if ok {
		for _, known := range bankCountries {
			if known.code == country {
				return country, nil
			}
		}
	}
	return "", invalidParam("country")
}

// requiredText is BankConnectionsController#required_text.
func requiredText(params writeParams, name string) (string, error) {
	text, err := params.text(name)
	if err != nil {
		return "", err
	}
	stripped := rubyStrip(text)
	if stripped == "" {
		return "", invalidParam(name)
	}
	return stripped, nil
}

// createBankConnection is BankConnectionsController#create.
func (s *Server) createBankConnection(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if !requireAdmin(w, r) {
		return
	}
	id, err := s.insertBankConnection(r.Context(), req)
	if s.writeFailed(w, r, err) {
		return
	}
	s.renderBankConnection(w, r, req.current, id, http.StatusCreated)
}

func (s *Server) insertBankConnection(ctx context.Context, req *writeRequest) (string, error) {
	country, err := countryParam(req.params["country"])
	if err != nil {
		return "", err
	}
	applicationID, err := requiredText(req.params, "application_id")
	if err != nil {
		return "", err
	}
	certificate, err := s.privateKeyParam(req.params)
	if err != nil {
		return "", err
	}
	id, err := s.queries.InsertBankConnection(ctx, store.InsertBankConnectionParams{
		FamilyID: req.current.Family.ID, CountryCode: &country, ApplicationID: &applicationID,
		ClientCertificate: certificate, Now: pgTimestamp(railsNow()),
	})
	if err != nil {
		return "", fmt.Errorf("create bank connection: %w", err)
	}
	return id, nil
}

// privateKeyParam is the key as client_certificate stores it.
func (s *Server) privateKeyParam(params writeParams) (*string, error) {
	key, err := requiredText(params, "private_key")
	if err != nil {
		return nil, err
	}
	if _, err := enablebanking.ParsePrivateKey(key); err != nil {
		return nil, unprocessableError(msgInvalidBankKey)
	}
	encrypted, err := s.decryptor.Encrypt(key, true)
	if err != nil {
		return nil, fmt.Errorf("encrypt private key: %w", err)
	}
	return &encrypted, nil
}

// updateBankConnection is BankConnectionsController#update.
func (s *Server) updateBankConnection(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if !requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	var id string
	err := s.inTx(ctx, func(q *store.Queries) error {
		connection, err := s.updateBankConnectionIn(ctx, q, req, r.PathValue("id"))
		id = connection.ID
		return err
	})
	if s.writeFailed(w, r, err) {
		return
	}
	s.renderBankConnection(w, r, req.current, id, http.StatusOK)
}

func (s *Server) updateBankConnectionIn(ctx context.Context, q *store.Queries, req *writeRequest, id string) (bankConnection, error) {
	params := req.params
	var country, applicationID, certificate *string
	if params.has("country") {
		value, err := countryParam(params["country"])
		if err != nil {
			return bankConnection{}, err
		}
		country = &value
	}
	if params.has("application_id") {
		value, err := requiredText(params, "application_id")
		if err != nil {
			return bankConnection{}, err
		}
		applicationID = &value
	}
	if params.has("private_key") {
		value, err := s.privateKeyParam(params)
		if err != nil {
			return bankConnection{}, err
		}
		certificate = value
	}
	credentials := country != nil || applicationID != nil || certificate != nil
	if !credentials && !params.has("sync_interval_minutes") {
		return bankConnection{}, invalidParam("body")
	}
	connection, err := s.bankConnectionByID(ctx, q, req.current, id)
	if err != nil {
		return connection, err
	}
	if credentials && connection.hasSession() {
		return connection, unprocessableError(msgCredentialsInUse)
	}
	changed := connection
	if country != nil {
		changed.CountryCode = country
	}
	if applicationID != nil {
		changed.ApplicationID = applicationID
	}
	if certificate != nil {
		changed.ClientCertificate = certificate
	}
	now := railsNow()
	if err := saveBankConnection(ctx, q, connection, changed, now); err != nil {
		return connection, err
	}
	if params.has("sync_interval_minutes") {
		return connection, saveSyncSchedule(ctx, q, connection.ID, params["sync_interval_minutes"], now)
	}
	return connection, nil
}

// saveSyncSchedule is BankConnectionsController#save_schedule: a known
// interval (compared with ==, so 15.0 is 15) sets the schedule, null
// removes it.
func saveSyncSchedule(ctx context.Context, q *store.Queries, itemID string, value any, now time.Time) error {
	schedule, err := q.GetSyncSchedule(ctx, store.GetSyncScheduleParams{SyncableType: "EnableBankingItem", SyncableID: itemID})
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load sync schedule: %w", err)
	}
	if value == nil {
		if !found {
			return nil
		}
		if err := q.DeleteSyncSchedule(ctx, schedule.ID); err != nil {
			return fmt.Errorf("delete sync schedule: %w", err)
		}
		return nil
	}
	minutes, ok := syncIntervalParam(value)
	if !ok {
		return invalidParam("sync_interval_minutes")
	}
	nextRun := pgTimestamp(nextScheduleBoundary(now, minutes))
	if !found {
		err := q.InsertSyncSchedule(ctx, store.InsertSyncScheduleParams{
			SyncableType: "EnableBankingItem", SyncableID: itemID, IntervalMinutes: minutes, NextRunAt: nextRun, Now: pgTimestamp(now),
		})
		if err != nil {
			return fmt.Errorf("create sync schedule: %w", err)
		}
		return nil
	}
	if schedule.IntervalMinutes == minutes {
		return nil
	}
	err = q.UpdateSyncSchedule(ctx, store.UpdateSyncScheduleParams{ID: schedule.ID, IntervalMinutes: minutes, NextRunAt: nextRun, Now: pgTimestamp(now)})
	if err != nil {
		return fmt.Errorf("update sync schedule: %w", err)
	}
	return nil
}

func syncIntervalParam(value any) (int32, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := decimal.NewFromString(number.String())
	if err != nil || !parsed.IsInteger() {
		return 0, false
	}
	for _, interval := range syncIntervals {
		if parsed.Equal(decimal.NewFromInt(int64(interval))) {
			return int32(interval), true
		}
	}
	return 0, false
}

// nextScheduleBoundary is SyncSchedule#next_boundary_after: the next
// multiple of the interval since the epoch.
func nextScheduleBoundary(now time.Time, minutes int32) time.Time {
	seconds := int64(minutes) * 60
	return time.Unix((now.Unix()/seconds+1)*seconds, 0).UTC()
}

// renderBankConnection is connection_json of a family's active connection.
func (s *Server) renderBankConnection(w http.ResponseWriter, r *http.Request, current *Current, id string, status int) {
	connections, err := s.bankConnections(r, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	for _, connection := range connections {
		if connection.ID == id {
			writeJSON(w, status, connection)
			return
		}
	}
	internalError(w, r, fmt.Errorf("bank connection %s gone after its write", id))
}

// destroyBankConnection is BankConnectionsController#destroy: the links
// go, the session is revoked at Enable Banking and forgotten, and
// DestroyJob deletes the connection.
func (s *Server) destroyBankConnection(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	if !requireAdmin(w, r) {
		return
	}
	ctx := r.Context()
	connection, err := s.bankConnectionByID(ctx, s.queries, req.current, r.PathValue("id"))
	if s.writeFailed(w, r, err) {
		return
	}
	var provider *enablebanking.Provider
	if connection.hasSession() {
		provider, err = s.bankProvider(connection)
		if s.writeFailed(w, r, err) {
			return
		}
	}
	if err := s.queries.DeleteBankConnectionLinks(ctx, connection.ID); err != nil {
		internalError(w, r, fmt.Errorf("unlink bank connection: %w", err))
		return
	}
	if connection.hasSession() {
		if err := s.revokeBankSession(ctx, connection, provider); s.bankWriteFailed(w, r, err) {
			return
		}
	}
	if err := s.destroyBankConnectionLater(ctx, req.current, connection.ID); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// revokeBankSession is EnableBankingItem#revoke_session: an Enable Banking
// error is logged, and the session is forgotten in any case.
func (s *Server) revokeBankSession(ctx context.Context, connection bankConnection, provider *enablebanking.Provider) error {
	var requestErr error
	if provider != nil {
		requestErr = provider.DeleteSession(ctx, *connection.session)
		var ebErr *enablebanking.Error
		if errors.As(requestErr, &ebErr) {
			slog.Warn("failed to revoke enable banking session", "item", connection.ID, "err", ebErr.Message)
			requestErr = nil
		}
	}
	cleared := connection
	cleared.session, cleared.SessionID, cleared.LastPsuIp, cleared.AuthorizationID = nil, nil, nil, nil
	cleared.SessionExpiresAt = pgtype.Timestamp{}
	err := s.inTx(ctx, func(q *store.Queries) error {
		return saveBankConnection(ctx, q, connection, cleared, railsNow())
	})
	if err != nil {
		return err
	}
	return requestErr
}

// destroyBankConnectionLater is DestroyableLater#destroy_later.
func (s *Server) destroyBankConnectionLater(ctx context.Context, current *Current, id string) error {
	claimed := false
	err := s.inTx(ctx, func(q *store.Queries) error {
		scheduled, err := q.LockBankConnectionForDeletion(ctx, id)
		if err != nil {
			return fmt.Errorf("lock bank connection: %w", err)
		}
		if scheduled != nil && *scheduled {
			return nil
		}
		claimed = true
		return q.SetBankConnectionScheduledForDeletion(ctx, store.SetBankConnectionScheduledForDeletionParams{ID: id, Scheduled: ptr(true)})
	})
	if err != nil {
		return fmt.Errorf("schedule bank connection deletion: %w", err)
	}
	enqueueErr := s.enqueueJob(ctx, current, "DestroyJob", railsjobs.Record("EnableBankingItem", id))
	if enqueueErr == nil {
		return nil
	}
	if claimed {
		err := s.queries.SetBankConnectionScheduledForDeletion(ctx, store.SetBankConnectionScheduledForDeletionParams{ID: id, Scheduled: ptr(false)})
		if err != nil {
			return fmt.Errorf("%w; restore scheduled_for_deletion: %w", enqueueErr, err)
		}
	}
	return enqueueErr
}
