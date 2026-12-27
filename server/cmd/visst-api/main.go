package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	"github.com/guusli/visst/server/internal/ebimport"
	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/jobqueue"
	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/scheduler"
	"github.com/guusli/visst/server/internal/syncs"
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
	if args := os.Args[1:]; len(args) > 0 {
		return runCommand(ctx, args, pool, cookies, decryptor)
	}

	bankingHTTP, err := enablebanking.HTTPClientFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	banking := enablebanking.NewClient(os.Getenv("ENABLE_BANKING_BASE_URL"), bankingHTTP)
	itemImporter := &ebimport.ItemImporter{Options: ebimport.Options{
		Client:      banking,
		Decryptor:   decryptor,
		ConsentDays: int(consentDays(os.Getenv("ENABLE_BANKING_CONSENT_DAYS"))),
	}}
	var server *api.Server
	queue, worker, err := newJobs(ctx, pool, func(ctx context.Context) (string, int, error) { return server.BrandFetch(ctx) }, itemImporter)
	if err != nil {
		return err
	}
	itemImporter.Options.Jobs = queue
	if err := scheduler.EnsureSchema(ctx, pool); err != nil {
		return err
	}
	cron := scheduler.New(scheduler.Config{
		Pool:     pool,
		Enqueuer: queue,
		Settings: func(ctx context.Context) (scheduler.Settings, error) { return server.ScheduleSettings(ctx) },
		ZoneName: api.ScheduleZoneName,
	})
	frontend, err := frontendFiles(os.Getenv("FRONTEND_DIR"))
	if err != nil {
		return err
	}
	server = api.NewServer(pool, cookies, decryptor, api.Config{
		Frontend:                 frontend,
		SelfHosted:               os.Getenv("SELF_HOSTED") == "true" || os.Getenv("SELF_HOSTING_ENABLED") == "true",
		SecureCookies:            os.Getenv("RAILS_ASSUME_SSL") != "false" && os.Getenv("RAILS_FORCE_SSL") != "false",
		AssumeSSL:                railsBoolEnv("RAILS_ASSUME_SSL", true),
		WebAuthn:                 webauthn.RelyingPartyFromEnv(os.Getenv),
		EnableBanking:            banking,
		BankAuthorizer:           itemImporter,
		EnableBankingConsentDays: consentDays(os.Getenv("ENABLE_BANKING_CONSENT_DAYS")),
		Jobs:                     queue,
	})
	return serveWithJobs(ctx, envOr("ADDR", ":3001"), server.Handler(), worker, cron)
}

// newJobs sets up the job queue, in the app's database, and the worker that
// runs its jobs in this process.
func newJobs(ctx context.Context, pool *pgxpool.Pool, brandFetch syncs.BrandFetch, itemImporter *ebimport.ItemImporter) (*jobqueue.Queue, *jobqueue.Worker, error) {
	if err := jobqueue.EnsureSchema(ctx, pool); err != nil {
		return nil, nil, err
	}
	concurrency, err := strconv.Atoi(envOr("JOBS_CONCURRENCY", "1"))
	if err != nil {
		return nil, nil, fmt.Errorf("JOBS_CONCURRENCY: %w", err)
	}
	queue, worker := jobqueue.New(pool, syncs.Config{
		Zones:                 api.FamilyZone,
		ExchangeRateTolerance: syncs.ExchangeRateToleranceFromEnv(os.Getenv("TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE")),
		BrandFetch:            brandFetch,
		ItemImporter:          itemImporter,
		ExchangeRates:         &exchangerates.Service{BaseURL: exchangerates.BaseURLFromEnv(os.Getenv)},
	}, jobqueue.WorkerConfig{Concurrency: concurrency})
	return queue, worker, nil
}

// serveWithJobs serves the app, works the queue and keeps the schedule until
// ctx ends.
func serveWithJobs(ctx context.Context, addr string, handler http.Handler, worker *jobqueue.Worker, cron *scheduler.Scheduler) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	workerErr := make(chan error, 1)
	go func() { workerErr <- worker.Run(ctx) }()
	cronErr := make(chan error, 1)
	go func() { cronErr <- cron.Run(ctx) }()
	serveErr := serve(ctx, addr, handler)
	stop()
	return errors.Join(serveErr, <-workerErr, <-cronErr)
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

// frontendFiles is the folder of the built frontend.
func frontendFiles(dir string) (fs.FS, error) {
	if dir == "" {
		return nil, nil
	}
	files := os.DirFS(dir)
	if _, err := fs.Stat(files, "index.html"); err != nil {
		return nil, fmt.Errorf("FRONTEND_DIR: %w", err)
	}
	return files, nil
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
