// Command ebrecord records what Enable Banking answers for a connection's
// first sync (the session, then per linked account BOOK transactions with
// strategy=longest, PDNG transactions and balances, every page) as
// importcompare canned answers, so real responses can be replayed through
// Rails and Go.
//
// It reads the connection from a database copy and decrypts it with
// SECRET_KEY_BASE from the environment; it prints no credentials. With
// -as-fixture the session id and the first linked account's ids are
// rewritten to importcompare's fixture connection.
//
//	SECRET_KEY_BASE=... go run ./cmd/ebrecord -db postgres://... -item <uuid> -out answers.yml -as-fixture
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/railscompat"
)

const (
	fixtureSession   = "5e55e55e-0000-4000-8000-000000000001"
	fixtureAccountID = "eb0eb0eb-0000-4000-8000-000000000001"
	fixtureUID       = "fixture-uid-one"
)

type answer struct {
	Method string            `yaml:"method"`
	Path   string            `yaml:"path"`
	Query  map[string]string `yaml:"query,omitempty"`
	Status int               `yaml:"status,omitempty"`
	Body   any               `yaml:"body"`
}

type linkedAccount struct {
	apiID, uid string
	stored     *string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ebrecord:", err)
		os.Exit(1)
	}
}

func run() error {
	dbURL := flag.String("db", "", "database holding the connection")
	itemID := flag.String("item", "", "enable_banking_items.id")
	out := flag.String("out", "", "file for the canned answers (YAML)")
	baseURL := flag.String("base-url", enablebanking.DefaultBaseURL, "Enable Banking API")
	asFixture := flag.Bool("as-fixture", false, "rewrite ids to importcompare's fixture connection")
	stored := flag.Bool("stored", false, "answer the transaction fetches with the rows stored in raw_transactions_payload instead of calling the API")
	since := flag.Int("since-days", 0, "record an incremental sync instead: BOOK from this many days back, without strategy=longest")
	flag.Parse()
	secret := os.Getenv("SECRET_KEY_BASE")
	if *dbURL == "" || *itemID == "" || *out == "" || secret == "" {
		return errors.New("needs -db, -item, -out and SECRET_KEY_BASE")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, *dbURL)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	primary, deterministic, salt := railscompat.DerivedEncryptionKeys(secret)
	decryptor, err := railscompat.NewDecryptor(primary, deterministic, salt)
	if err != nil {
		return err
	}
	var appID, certificate, sessionID string
	err = conn.QueryRow(ctx, `SELECT application_id, client_certificate, session_id FROM enable_banking_items WHERE id = $1`, *itemID).
		Scan(&appID, &certificate, &sessionID)
	if err != nil {
		return fmt.Errorf("load item: %w", err)
	}
	if certificate, err = decryptor.Decrypt(certificate); err != nil {
		return fmt.Errorf("decrypt key: %w", err)
	}
	if sessionID, err = decryptor.Decrypt(sessionID); err != nil {
		return fmt.Errorf("decrypt session: %w", err)
	}
	key, err := enablebanking.ParsePrivateKey(certificate)
	if err != nil {
		return err
	}
	accounts, err := linkedAccounts(ctx, conn, *itemID)
	if err != nil {
		return err
	}
	httpClient, err := enablebanking.HTTPClientFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	provider := enablebanking.NewClient(*baseURL, httpClient).Provider(appID, key)
	if *stored {
		for i := range accounts {
			if accounts[i].stored, err = decryptStored(decryptor, accounts[i].stored); err != nil {
				return err
			}
		}
	} else {
		for i := range accounts {
			accounts[i].stored = nil
		}
	}
	answers, err := record(ctx, provider, sessionID, accounts, *since)
	if err != nil {
		return err
	}
	text, err := yaml.Marshal(answers)
	if err != nil {
		return err
	}
	if *asFixture && len(accounts) > 0 {
		text = []byte(strings.NewReplacer(
			sessionID, fixtureSession, accounts[0].apiID, fixtureAccountID, accounts[0].uid, fixtureUID,
		).Replace(string(text)))
	}
	if err := os.WriteFile(*out, text, 0o600); err != nil {
		return err
	}
	fmt.Printf("recorded %d answers for %d linked accounts into %s\n", len(answers), len(accounts), *out)
	return nil
}

func linkedAccounts(ctx context.Context, conn *pgx.Conn, itemID string) ([]linkedAccount, error) {
	rows, err := conn.Query(ctx, `SELECT eba.account_id, eba.uid, eba.raw_transactions_payload::text FROM enable_banking_accounts eba
		INNER JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
		WHERE eba.enable_banking_item_id = $1 ORDER BY eba.created_at`, itemID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (linkedAccount, error) {
		var a linkedAccount
		return a, row.Scan(&a.apiID, &a.uid, &a.stored)
	})
}

func record(ctx context.Context, provider *enablebanking.Provider, sessionID string, accounts []linkedAccount, sinceDays int) ([]answer, error) {
	session, err := provider.Session(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("session: %w", err)
	}
	answers := []answer{{Method: "GET", Path: "/sessions/" + sessionID, Body: decode(session)}}
	today := time.Now().UTC()
	for _, a := range accounts {
		if a.stored != nil {
			answers = append(answers, storedAnswers(a)...)
			balances, err := provider.AccountBalances(ctx, a.apiID, nil)
			if err != nil {
				return nil, fmt.Errorf("balances: %w", err)
			}
			answers = append(answers, answer{Method: "GET", Path: "/accounts/" + a.apiID + "/balances", Body: decode(balances)})
			continue
		}
		bookQuery := enablebanking.TransactionsQuery{TransactionStatus: "BOOK", Strategy: "longest", Today: today}
		if sinceDays > 0 {
			from := today.AddDate(0, 0, -sinceDays)
			bookQuery = enablebanking.TransactionsQuery{TransactionStatus: "BOOK", DateFrom: &from, Today: today}
		}
		book, err := pages(ctx, provider, a.apiID, bookQuery)
		if err != nil {
			return nil, err
		}
		answers = append(answers, book...)
		from := today.AddDate(0, 0, -30)
		pending, err := pages(ctx, provider, a.apiID, enablebanking.TransactionsQuery{TransactionStatus: "PDNG", DateFrom: &from, Today: today})
		if err != nil {
			return nil, err
		}
		answers = append(answers, pending...)
		balances, err := provider.AccountBalances(ctx, a.apiID, nil)
		if err != nil {
			return nil, fmt.Errorf("balances: %w", err)
		}
		answers = append(answers, answer{Method: "GET", Path: "/accounts/" + a.apiID + "/balances", Body: decode(balances)})
	}
	return answers, nil
}

// pages follows the continuation keys, one canned answer per page.
func pages(ctx context.Context, provider *enablebanking.Provider, accountID string, query enablebanking.TransactionsQuery) ([]answer, error) {
	var answers []answer
	for page := 0; page < 50; page++ {
		text, err := provider.AccountTransactions(ctx, accountID, query)
		if err != nil {
			return nil, fmt.Errorf("%s transactions: %w", query.TransactionStatus, err)
		}
		body := decode(text)
		match := map[string]string{"transaction_status": query.TransactionStatus, "continuation_key": ""}
		if query.ContinuationKey != nil {
			match["continuation_key"] = *query.ContinuationKey
		}
		answers = append(answers, answer{Method: "GET", Path: "/accounts/" + accountID + "/transactions", Query: match, Body: body})
		object, _ := body.(map[string]any)
		next, _ := object["continuation_key"].(string)
		if next == "" {
			return answers, nil
		}
		query.ContinuationKey = &next
	}
	return answers, errors.New("more than 50 pages")
}

func decode(text string) any {
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return text
	}
	return value
}

// decryptStored reads an encrypted jsonb column ({"p":..,"h":..} as
// Postgres keeps it) as its JSON plaintext.
func decryptStored(decryptor *railscompat.Decryptor, text *string) (*string, error) {
	if text == nil {
		return nil, nil
	}
	var envelope struct {
		P string          `json:"p"`
		H json.RawMessage `json:"h"`
	}
	if err := json.Unmarshal([]byte(*text), &envelope); err != nil || envelope.P == "" {
		return text, nil
	}
	message, err := json.Marshal(map[string]any{"p": envelope.P, "h": envelope.H})
	if err != nil {
		return nil, err
	}
	plain, err := decryptor.Decrypt(string(message))
	if err != nil {
		return nil, fmt.Errorf("decrypt stored rows: %w", err)
	}
	return &plain, nil
}

// storedAnswers are the stored rows as one BOOK and one PDNG page, without
// the importer's own _pending tag.
func storedAnswers(a linkedAccount) []answer {
	var rows []map[string]any
	_ = json.Unmarshal([]byte(*a.stored), &rows)
	book, pending := []any{}, []any{}
	for _, row := range rows {
		isPending := row["_pending"] == true || row["status"] == "PDNG"
		delete(row, "_pending")
		if isPending {
			pending = append(pending, row)
		} else {
			book = append(book, row)
		}
	}
	path := "/accounts/" + a.apiID + "/transactions"
	return []answer{
		{Method: "GET", Path: path, Query: map[string]string{"transaction_status": "BOOK", "continuation_key": ""}, Body: map[string]any{"transactions": book, "continuation_key": nil}},
		{Method: "GET", Path: path, Query: map[string]string{"transaction_status": "PDNG", "continuation_key": ""}, Body: map[string]any{"transactions": pending, "continuation_key": nil}},
	}
}
