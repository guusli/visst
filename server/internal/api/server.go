// Package api serves the endpoints of docs/api/openapi.yml from Go.
package api

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
	"github.com/guusli/visst/server/internal/webauthn"
)

type Config struct {
	// Frontend is the built frontend.
	Frontend   fs.FS
	SelfHosted bool
	// The session cookie is only marked Secure when Rails would, behind SSL.
	SecureCookies bool
	// Rails' config.assume_ssl: every request counts as HTTPS in the URLs it builds.
	AssumeSSL bool
	// WebAuthn is the relying party passkeys are registered for.
	WebAuthn webauthn.RelyingParty
	// EnableBanking calls the Enable Banking API (ENABLE_BANKING_BASE_URL);
	// without it the writes that call it go to Rails.
	EnableBanking *enablebanking.Client
	// BankAuthorizer stores the session of a bank that was just connected.
	BankAuthorizer BankAuthorizer
	// EnableBankingConsentDays is config.x.enable_banking.consent_days.
	EnableBankingConsentDays int64
	// SyncJobs, when set (GO_JOBS=1), takes the jobs the writes enqueue:
	// Go's queue runs the classes it registered, Sidekiq the others.
	SyncJobs SyncJobs
}

type Server struct {
	pool      *pgxpool.Pool
	queries   *store.Queries
	cookies   *railscompat.Cookies
	decryptor *railscompat.Decryptor
	config    Config
	rails     http.Handler
	// jobs enqueues Sidekiq jobs for the Rails worker. It is nil without
	// REDIS_URL: a write that has to enqueue then goes to Rails.
	jobs     *railsjobs.Client
	attempts *rateLimiter
}

func NewServer(pool *pgxpool.Pool, cookies *railscompat.Cookies, decryptor *railscompat.Decryptor, jobs *railsjobs.Client, config Config) *Server {
	return &Server{pool: pool, queries: store.New(pool), cookies: cookies, decryptor: decryptor, jobs: jobs, config: config, attempts: newRateLimiter()}
}

// Handler serves the endpoints ported to Go. Every other request, including
// writes to the same paths, goes to rails when it is set.
func (s *Server) Handler(rails http.Handler) http.Handler {
	s.rails = rails
	mux := http.NewServeMux()
	switch {
	case s.config.Frontend != nil:
		mux.Handle("/", frontendHandler(s.config.Frontend))
	case rails != nil:
		mux.Handle("/", rails)
	}
	mux.HandleFunc("GET /up", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET "+enableBankingCallbackURL, s.returnFromBank)
	mux.Handle("GET /api/v1/me", s.authenticated(s.getMe))
	mux.Handle("GET /api/v1/accounts", s.authenticated(s.listAccounts))
	mux.Handle("GET /api/v1/dashboard", s.authenticated(s.getDashboard))
	mux.Handle("GET /api/v1/transactions", s.authenticated(s.listTransactions))
	// settings reads
	mux.Handle("GET /api/v1/tags", s.authenticated(s.listTags))
	mux.Handle("GET /api/v1/categories", s.authenticated(s.listCategories))
	mux.Handle("GET /api/v1/merchants", s.authenticated(s.listMerchants))
	mux.Handle("GET /api/v1/family", s.authenticated(s.getFamily))
	mux.Handle("GET /api/v1/server_settings", s.authenticated(s.getServerSettings))
	mux.Handle("GET /api/v1/sync", s.authenticated(s.getSync))
	mux.Handle("GET /api/v1/me/passkeys", s.authenticated(s.listPasskeys))
	// transaction reads
	mux.Handle("GET /api/v1/transactions/uncategorized", s.authenticated(s.getUncategorizedGroup))
	mux.Handle("GET /api/v1/transactions/{id}", s.entryRoute(s.getTransaction))
	mux.Handle("GET /api/v1/transactions/{id}/duplicate_candidates", s.entryRoute(s.listDuplicateCandidates))
	mux.Handle("GET /api/v1/transactions/{id}/transfer_candidates", s.entryRoute(s.listTransferCandidates))
	// account reads
	mux.Handle("GET /api/v1/accounts/{id}", s.authenticated(s.getAccount))
	mux.Handle("GET /api/v1/accounts/{id}/balances", s.authenticated(s.getAccountBalances))
	mux.Handle("GET /api/v1/accounts/{account_id}/balance_updates", s.authenticated(s.listBalanceUpdates))
	mux.Handle("GET /api/v1/accounts/{account_id}/sharing", s.authenticated(s.getAccountSharing))
	mux.Handle("GET /api/v1/bank_connections", s.authenticated(s.listBankConnections))
	// transaction writes
	mux.Handle("PATCH /api/v1/transactions/{id}", s.jobsWriteRoute(s.updateTransaction))
	mux.Handle("PUT /api/v1/transactions/{id}", s.jobsWriteRoute(s.updateTransaction))
	mux.Handle("DELETE /api/v1/transactions/{id}", s.jobsWriteRoute(s.destroyTransaction))
	mux.Handle("POST /api/v1/transactions/bulk_update", s.jobsWriteRoute(s.bulkUpdateTransactions))
	mux.Handle("POST /api/v1/transactions/bulk_delete", s.jobsWriteRoute(s.bulkDestroyTransactions))
	mux.Handle("POST /api/v1/transactions/{id}/unlock", s.jobsWriteRoute(s.unlockTransaction))
	// split writes
	mux.Handle("PUT /api/v1/transactions/{id}/split", s.jobsWriteRoute(s.splitTransaction))
	mux.Handle("DELETE /api/v1/transactions/{id}/split", s.jobsWriteRoute(s.unsplitTransaction))
	mux.Handle("POST /api/v1/transactions/auto_categorize", s.jobsWriteRoute(s.autoCategorize))

	// transfer and duplicate writes
	mux.Handle("PUT /api/v1/transactions/{id}/transfer", s.jobsWriteRoute(s.linkTransfer))
	mux.Handle("DELETE /api/v1/transactions/{id}/transfer", s.jobsWriteRoute(s.unlinkTransfer))
	mux.Handle("POST /api/v1/transactions/{id}/merge", s.jobsWriteRoute(s.mergeDuplicate))
	mux.Handle("POST /api/v1/transactions/{id}/dismiss_duplicate", s.writeRoute(s.dismissDuplicate))
	// catalog writes
	mux.Handle("POST /api/v1/categories", s.writeRoute(s.createCategory))
	mux.Handle("PATCH /api/v1/categories/{id}", s.writeRoute(s.updateCategory))
	mux.Handle("DELETE /api/v1/categories/{id}", s.writeRoute(s.destroyCategory))
	mux.Handle("POST /api/v1/categories/merge", s.writeRoute(s.mergeCategories))
	mux.Handle("POST /api/v1/categories/defaults", s.writeRoute(s.createDefaultCategories))
	mux.Handle("POST /api/v1/tags", s.writeRoute(s.createTag))
	mux.Handle("PATCH /api/v1/tags/{id}", s.writeRoute(s.updateTag))
	mux.Handle("DELETE /api/v1/tags/{id}", s.writeRoute(s.destroyTag))
	mux.Handle("POST /api/v1/merchants", s.writeRoute(s.createMerchant))
	mux.Handle("PATCH /api/v1/merchants/{id}", s.writeRoute(s.updateMerchant))
	mux.Handle("DELETE /api/v1/merchants/{id}", s.writeRoute(s.destroyMerchant))
	mux.Handle("POST /api/v1/merchants/merge", s.writeRoute(s.mergeMerchants))
	// account writes
	mux.Handle("PATCH /api/v1/accounts/{id}", s.writeRoute(s.updateAccount))
	mux.Handle("DELETE /api/v1/accounts/{id}", s.writeRoute(s.destroyAccount))
	mux.Handle("POST /api/v1/accounts/{account_id}/sync", s.writeRoute(s.syncAccount))
	mux.Handle("PATCH /api/v1/accounts/{account_id}/sharing", s.writeRoute(s.updateAccountSharing))
	mux.Handle("POST /api/v1/accounts/{account_id}/balance_updates", s.writeRoute(s.createBalanceUpdate))
	mux.Handle("PATCH /api/v1/balance_updates/{id}", s.writeRoute(s.updateBalanceUpdate))
	mux.Handle("DELETE /api/v1/balance_updates/{id}", s.writeRoute(s.destroyBalanceUpdate))
	// household writes
	mux.Handle("PATCH /api/v1/me", s.writeRoute(s.updateMe))
	mux.Handle("PATCH /api/v1/family", s.writeRoute(s.updateFamily))
	mux.Handle("DELETE /api/v1/family/members/{id}", s.writeRoute(s.destroyMember))
	mux.Handle("POST /api/v1/family/invitations", s.writeRoute(s.createInvitation))
	mux.Handle("DELETE /api/v1/family/invitations/{id}", s.writeRoute(s.destroyInvitation))
	mux.Handle("POST /api/v1/family/clear_cache", s.writeRoute(s.clearCache))
	mux.Handle("PATCH /api/v1/server_settings", s.writeRoute(s.updateServerSettings))
	mux.Handle("POST /api/v1/sync", s.writeRoute(s.createSync))
	mux.Handle("DELETE /api/v1/sync", s.writeRoute(s.destroySync))
	// account auth writes
	mux.Handle("PUT /api/v1/me/password", s.jobsWriteRoute(s.updatePassword))
	mux.Handle("DELETE /api/v1/me", s.jobsWriteRoute(s.destroyMe))
	mux.Handle("DELETE /api/v1/session", s.writeRoute(s.destroySession))
	// signing in
	mux.Handle("POST /api/v1/session", s.publicRoute(s.signIn))
	mux.Handle("POST /api/v1/session/passkey-options", s.publicRoute(s.passkeySignInOptions))
	mux.Handle("POST /api/v1/session/passkey", s.publicRoute(s.passkeySignIn))
	mux.Handle("POST /api/v1/invitations/lookup", s.publicRoute(s.showInvitation))
	mux.Handle("POST /api/v1/invitations/accept", s.publicRoute(s.acceptInvitation))
	// passkey writes
	mux.Handle("POST /api/v1/me/passkeys/options", s.jobsWriteRoute(s.passkeyOptionsCreate))
	mux.Handle("POST /api/v1/me/passkeys", s.jobsWriteRoute(s.passkeyCreate))
	mux.Handle("DELETE /api/v1/me/passkeys/{id}", s.writeRoute(s.passkeyDestroy))
	// bank connection writes
	mux.Handle("GET /api/v1/bank_connections/{id}/banks", s.authenticated(s.listBanks))
	mux.Handle("POST /api/v1/bank_connections", s.writeRoute(s.createBankConnection))
	mux.Handle("PATCH /api/v1/bank_connections/{id}", s.writeRoute(s.updateBankConnection))
	mux.Handle("PUT /api/v1/bank_connections/{id}", s.writeRoute(s.updateBankConnection))
	mux.Handle("DELETE /api/v1/bank_connections/{id}", s.jobsWriteRoute(s.destroyBankConnection))
	mux.Handle("POST /api/v1/bank_connections/{id}/authorize", s.writeRoute(s.authorizeBankConnection))
	mux.Handle("POST /api/v1/bank_connections/{id}/accounts", s.jobsWriteRoute(s.setUpBankAccounts))
	mux.Handle("POST /api/v1/bank_connections/{bank_connection_id}/sync", s.jobsWriteRoute(s.createBankConnectionSync))
	mux.Handle("DELETE /api/v1/bank_connections/{bank_connection_id}/sync", s.writeRoute(s.destroyBankConnectionSync))
	mux.Handle("DELETE /api/v1/accounts/{id}/bank_link", s.writeRoute(s.unlinkAccount))
	return secured(mux)
}

const (
	msgUnauthenticated = "Sign in to continue."
	msgInvalidParam    = "Invalid value for %s."
	msgNotFound        = "Not found."
)

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Error("write response", "err", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func internalError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "Something went wrong.")
}
