// Package maintenance is the bodies of Rails' scheduled clean-up jobs that
// only touch rows: DataCleanerJob, DebugLogCleanupJob and
// SessionCleanerJob.
package maintenance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/debuglog"
)

const (
	// DataCleanerJob keeps unlinked merchant associations 30 days.
	merchantAssociationDays = 30
	// Session::INACTIVITY_TIMEOUT.
	sessionInactivityDays = 30
)

type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Config is what the jobs read from Rails' configuration.
type Config struct {
	// ConsentDays is config.x.enable_banking.consent_days.
	ConsentDays int
	// DebugLogRetentionDays is config.x.debug_log.retention_days.
	DebugLogRetentionDays int
	Clock                 func() time.Time
}

// ConfigFromEnv reads ENABLE_BANKING_CONSENT_DAYS and
// DEBUG_LOG_RETENTION_DAYS as Rails' initializers do.
func ConfigFromEnv(getenv func(string) string) Config {
	return Config{
		ConsentDays:           consentDays(getenv("ENABLE_BANKING_CONSENT_DAYS")),
		DebugLogRetentionDays: retentionDays(getenv("DEBUG_LOG_RETENTION_DAYS")),
	}
}

var digitsOnly = regexp.MustCompile(`^[0-9]+$`)

// consentDays is config/initializers/enable_banking.rb: digits only and
// positive, else 180.
func consentDays(raw string) int {
	if strings.TrimSpace(raw) != "" && digitsOnly.MatchString(raw) {
		if days, err := strconv.Atoi(raw); err == nil && days > 0 {
			return days
		}
	}
	return 180
}

// retentionDays is ENV.fetch("DEBUG_LOG_RETENTION_DAYS", "90").to_i, 90
// unless positive.
func retentionDays(raw string) int {
	if days := rubyToI(raw); days > 0 {
		return days
	}
	return 90
}

// rubyToI is String#to_i: leading whitespace, a sign, then digits.
func rubyToI(s string) int {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	sign := 1
	if s != "" && (s[0] == '+' || s[0] == '-') {
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
	}
	n := 0
	for _, r := range s {
		if r == '_' {
			continue
		}
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
		if n > 1<<40 {
			break
		}
	}
	return sign * n
}

type Cleaner struct {
	config Config
}

func New(config Config) *Cleaner {
	if config.Clock == nil {
		config.Clock = time.Now
	}
	if config.ConsentDays <= 0 {
		config.ConsentDays = 180
	}
	if config.DebugLogRetentionDays <= 0 {
		config.DebugLogRetentionDays = 90
	}
	return &Cleaner{config: config}
}

// now is Time.current in the job's zone, to the microsecond.
func (c *Cleaner) now(zone *time.Location) time.Time {
	return c.config.Clock().In(zone).Truncate(time.Microsecond)
}

// daysAgo is n.days.ago: calendar days back in the job's zone.
func daysAgo(now time.Time, n int) pgtype.Timestamp {
	return stamp(now.AddDate(0, 0, -n))
}

func stamp(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

// DebugLogCleanup is DebugLogCleanupJob#perform.
func (c *Cleaner) DebugLogCleanup(ctx context.Context, db DB, zone *time.Location) error {
	tag, err := db.Exec(ctx, `DELETE FROM debug_log_entries WHERE created_at < $1`, daysAgo(c.now(zone), c.config.DebugLogRetentionDays))
	if err != nil {
		return fmt.Errorf("delete old debug log entries: %w", err)
	}
	if tag.RowsAffected() > 0 {
		slog.Info("DebugLogCleanupJob: deleted debug log entries", "count", tag.RowsAffected(), "older_than_days", c.config.DebugLogRetentionDays)
	}
	return nil
}

// SessionCleaner is SessionCleanerJob#perform (Session.clean): each
// session inactive for 30 days is checked again under its row lock and
// destroyed, decrementing its user's sessions_count.
func (c *Cleaner) SessionCleaner(ctx context.Context, db DB, zone *time.Location) error {
	ids, err := queryIDs(ctx, db, `SELECT id FROM sessions WHERE updated_at < $1 ORDER BY id`, daysAgo(c.now(zone), sessionInactivityDays))
	if err != nil {
		return fmt.Errorf("inactive sessions: %w", err)
	}
	deleted := 0
	for _, id := range ids {
		destroyed, err := c.destroyInactiveSession(ctx, db, zone, id)
		if err != nil {
			return err
		}
		if destroyed {
			deleted++
		}
	}
	if deleted > 0 {
		slog.Info("SessionCleanerJob: deleted inactive sessions", "count", deleted)
	}
	return nil
}

func (c *Cleaner) destroyInactiveSession(ctx context.Context, db DB, zone *time.Location, id string) (bool, error) {
	destroyed := false
	err := inTransaction(ctx, db, func(tx pgx.Tx) error {
		var userID string
		var updatedAt time.Time
		err := tx.QueryRow(ctx, `SELECT user_id, updated_at FROM sessions WHERE id = $1 LIMIT 1 FOR UPDATE`, id).Scan(&userID, &updatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock session %s: %w", id, err)
		}
		if !updatedAt.Before(daysAgo(c.now(zone), sessionInactivityDays).Time) {
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE id = $1`, id); err != nil {
			return fmt.Errorf("destroy session %s: %w", id, err)
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET sessions_count = COALESCE(sessions_count, 0) - 1 WHERE id = $1`, userID); err != nil {
			return fmt.Errorf("sessions_count of user %s: %w", userID, err)
		}
		destroyed = true
		return nil
	})
	return destroyed, err
}

// DataCleaner is DataCleanerJob#perform: merchant associations unlinked
// over 30 days ago are deleted, then the stale Enable Banking PSU IPs are
// cleared, each with a debug log entry.
func (c *Cleaner) DataCleaner(ctx context.Context, db DB, zone *time.Location) error {
	tag, err := db.Exec(ctx, `DELETE FROM family_merchant_associations WHERE unlinked_at < $1`, daysAgo(c.now(zone), merchantAssociationDays))
	if err != nil {
		return fmt.Errorf("delete old merchant associations: %w", err)
	}
	if tag.RowsAffected() > 0 {
		slog.Info("DataCleanerJob: deleted old merchant associations", "count", tag.RowsAffected())
	}
	return c.cleanStaleEnableBankingPSUIPs(ctx, db, zone)
}

type psuItem struct {
	id                               string
	familyID                         string
	name, countryCode, applicationID *string
}

// cleanStaleEnableBankingPSUIPs is clean_stale_enable_banking_psu_ips:
// EnableBankingItem.with_stale_psu_ip.find_each { update!(last_psu_ip: nil) }.
func (c *Cleaner) cleanStaleEnableBankingPSUIPs(ctx context.Context, db DB, zone *time.Location) error {
	now := c.now(zone)
	rows, err := db.Query(ctx, `SELECT id, family_id, name, country_code, application_id FROM enable_banking_items
		WHERE last_psu_ip IS NOT NULL AND (
		  (session_expires_at IS NOT NULL AND session_expires_at <= $1) OR
		  (session_expires_at IS NULL AND requested_consent_valid_until IS NOT NULL AND requested_consent_valid_until <= $1) OR
		  (session_expires_at IS NULL AND requested_consent_valid_until IS NULL AND updated_at <= $2))
		ORDER BY id`, stamp(now), daysAgo(now, c.config.ConsentDays))
	if err != nil {
		return fmt.Errorf("Enable Banking items with a stale PSU IP: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (psuItem, error) {
		var item psuItem
		err := row.Scan(&item.id, &item.familyID, &item.name, &item.countryCode, &item.applicationID)
		return item, err
	})
	if err != nil {
		return fmt.Errorf("Enable Banking items with a stale PSU IP: %w", err)
	}
	for _, item := range items {
		if err := c.clearPSUIP(ctx, db, item, zone); err != nil {
			return err
		}
	}
	return nil
}

func (c *Cleaner) clearPSUIP(ctx context.Context, db DB, item psuItem, zone *time.Location) error {
	if err := validateItem(item); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `UPDATE enable_banking_items SET last_psu_ip = NULL, updated_at = $2 WHERE id = $1`, item.id, stamp(c.now(zone))); err != nil {
		return fmt.Errorf("clear last_psu_ip of Enable Banking item %s: %w", item.id, err)
	}
	err := debuglog.Write(ctx, db, debuglog.Entry{
		Category: "background_jobs", Level: "info", Message: "Cleared stale Enable Banking last_psu_ip",
		Source: "DataCleanerJob", FamilyID: item.familyID,
		Metadata: []debuglog.Field{{Key: "enable_banking_item_id", Value: item.id}},
	}, c.now(zone))
	if err != nil {
		slog.Error("DebugLogEntry.capture failed", "err", err)
	}
	return nil
}

// validateItem is EnableBankingItem's validations on update: name,
// country_code and application_id present.
func validateItem(item psuItem) error {
	var messages []string
	for _, field := range []struct {
		label string
		value *string
	}{{"Name", item.name}, {"Country code", item.countryCode}, {"Application", item.applicationID}} {
		if field.value == nil || strings.TrimSpace(*field.value) == "" {
			messages = append(messages, field.label+" can't be blank")
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return fmt.Errorf("Validation failed: %s", strings.Join(messages, ", "))
}

func queryIDs(ctx context.Context, db DB, sql string, args ...any) ([]string, error) {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func inTransaction(ctx context.Context, db DB, work func(tx pgx.Tx) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := work(tx); err != nil {
		if rollbackErr := tx.Rollback(ctx); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			return errors.Join(err, rollbackErr)
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
