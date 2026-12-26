package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/webauthn"
)

func main() {
	if err := run(); err != nil {
		slog.Error("visst-api stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	secretKeyBase, err := requiredEnv("SECRET_KEY_BASE")
	if err != nil {
		return err
	}
	databaseURL, err := requiredEnv("DATABASE_URL")
	if err != nil {
		return err
	}
	cookies, err := railscompat.NewCookies(secretKeyBase)
	if err != nil {
		return err
	}
	decryptor, err := newDecryptor(secretKeyBase)
	if err != nil {
		return err
	}
	poolConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	// The queries switch filters on and off with parameters, and a generic
	// plan for those is several times slower than one made for the values.
	poolConfig.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer pool.Close()

	jobs, err := newJobs(os.Getenv("REDIS_URL"))
	if err != nil {
		return err
	}
	if jobs != nil {
		defer jobs.Close()
	}

	bankingHTTP, err := enablebanking.HTTPClientFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	server := api.NewServer(pool, cookies, decryptor, jobs, api.Config{
		SelfHosted:               os.Getenv("SELF_HOSTED") == "true" || os.Getenv("SELF_HOSTING_ENABLED") == "true",
		SecureCookies:            os.Getenv("RAILS_ASSUME_SSL") != "false" && os.Getenv("RAILS_FORCE_SSL") != "false",
		AssumeSSL:                railsBoolEnv("RAILS_ASSUME_SSL", true),
		WebAuthn:                 webauthn.RelyingPartyFromEnv(os.Getenv),
		EnableBanking:            enablebanking.NewClient(os.Getenv("ENABLE_BANKING_BASE_URL"), bankingHTTP),
		EnableBankingConsentDays: consentDays(os.Getenv("ENABLE_BANKING_CONSENT_DAYS")),
	})
	rails, err := railsProxy(os.Getenv("RAILS_URL"))
	if err != nil {
		return err
	}
	return serve(ctx, envOr("ADDR", ":3001"), server.Handler(rails))
}

// newDecryptor uses explicit Active Record encryption keys when all three are
// set, and otherwise derives them from SECRET_KEY_BASE as self-hosted Rails does.
func newDecryptor(secretKeyBase string) (*railscompat.Decryptor, error) {
	primary := os.Getenv("ACTIVE_RECORD_ENCRYPTION_PRIMARY_KEY")
	deterministic := os.Getenv("ACTIVE_RECORD_ENCRYPTION_DETERMINISTIC_KEY")
	salt := os.Getenv("ACTIVE_RECORD_ENCRYPTION_KEY_DERIVATION_SALT")
	if primary == "" || deterministic == "" || salt == "" {
		primary, deterministic, salt = railscompat.DerivedEncryptionKeys(secretKeyBase)
	}
	return railscompat.NewDecryptor(primary, deterministic, salt)
}

// newJobs connects to the Sidekiq Redis Rails uses. Without REDIS_URL Go
// enqueues nothing, and writes that enqueue jobs are left to Rails.
func newJobs(redisURL string) (*railsjobs.Client, error) {
	if redisURL == "" {
		slog.Info("REDIS_URL is not set: writes that enqueue jobs go to Rails")
		return nil, nil
	}
	return railsjobs.New(redisURL)
}

func serve(ctx context.Context, addr string, handler http.Handler) error {
	httpServer := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	errs := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", addr)
		errs <- httpServer.ListenAndServe()
	}()
	select {
	case err := <-errs:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		return nil
	}
}

func requiredEnv(name string) (string, error) {
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return value, nil
}

// railsBoolEnv reads a flag as ActiveModel::Type::Boolean casts
// ENV.fetch(name, fallback): unset gives the fallback, empty and the false
// words give false, anything else true.
func railsBoolEnv(name string, fallback bool) bool {
	value, ok := os.LookupEnv(name)
	if !ok {
		return fallback
	}
	switch value {
	case "", "0", "f", "F", "false", "FALSE", "off", "OFF":
		return false
	}
	return true
}

// consentDays is config/initializers/enable_banking.rb: digits only and
// positive, else 180.
func consentDays(raw string) int64 {
	if strings.TrimSpace(raw) != "" && digitsOnly.MatchString(raw) {
		if days, err := strconv.ParseInt(raw, 10, 64); err == nil && days > 0 {
			return days
		}
	}
	return 180
}

var digitsOnly = regexp.MustCompile(`^[0-9]+$`)

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
