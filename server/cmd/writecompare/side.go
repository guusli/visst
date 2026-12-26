package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	railsSide = "rails"
	goSide    = "go"
)

// side is one backend under comparison with the database copy and Redis DB
// it writes to.
type side struct {
	name    string
	baseURL string
	// host is the Host header both sides get (the Rails address), so URLs
	// built from it agree.
	host   string
	db     *pgxpool.Pool
	redis  *redis.Client
	client *http.Client
}

type response struct {
	status  int
	header  http.Header
	body    []byte
	started time.Time
	ended   time.Time
}

func (r response) took() time.Duration { return r.ended.Sub(r.started) }

// checkTargets refuses databases without the snapshot (so never the
// original) and the Redis DB the spike Rails uses.
func (s *side) checkTargets(ctx context.Context, sourceDB string) error {
	var database string
	var hasSnapshot bool
	err := s.db.QueryRow(ctx, `SELECT current_database(),
		EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'reset' AND pronamespace = 'writecompare'::regnamespace)`).
		Scan(&database, &hasSnapshot)
	if err != nil {
		return fmt.Errorf("%s database: %w", s.name, err)
	}
	if database == sourceDB {
		return fmt.Errorf("%s database is %s, the original: point it at a copy (wc.sh create-dbs)", s.name, database)
	}
	if !hasSnapshot {
		return fmt.Errorf("%s database %s has no writecompare snapshot: run wc.sh create-dbs", s.name, database)
	}
	if s.redis.Options().DB == 0 {
		return fmt.Errorf("%s Redis is DB 0, which the spike Rails uses: give a DB number of its own", s.name)
	}
	return s.redis.Ping(ctx).Err()
}

func (s *side) snapshotDigest(ctx context.Context) (string, error) {
	var digest string
	err := s.db.QueryRow(ctx, `SELECT writecompare.snapshot_digest()`).Scan(&digest)
	return digest, err
}

func (s *side) snapshotUUIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT writecompare.snapshot_uuids()`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *side) reset(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `SELECT writecompare.reset()`); err != nil {
		return fmt.Errorf("%s reset: %w", s.name, err)
	}
	return nil
}

func (s *side) runSQL(ctx context.Context, sql string) error {
	if strings.TrimSpace(sql) == "" {
		return nil
	}
	if _, err := s.db.Exec(ctx, sql, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("%s setup SQL: %w", s.name, err)
	}
	return nil
}

func (s *side) flushRedis(ctx context.Context) error {
	if err := s.redis.FlushDB(ctx).Err(); err != nil {
		return fmt.Errorf("%s flush Redis: %w", s.name, err)
	}
	return nil
}

// runRedis runs a case's setup_redis commands on this side's Redis DB.
func (s *side) runRedis(ctx context.Context, commands [][]string) error {
	for _, command := range commands {
		args := make([]any, len(command))
		for i, arg := range command {
			args[i] = arg
		}
		if err := s.redis.Do(ctx, args...).Err(); err != nil {
			return fmt.Errorf("%s setup Redis %v: %w", s.name, command, err)
		}
	}
	return nil
}

// signIn gets a CSRF token from GET /api/v1/me and the session cookie as
// Rails updates it there.
func (s *side) signIn(ctx context.Context, cookie string) (token string, jar cookieJar, err error) {
	jar = parseCookieHeader(cookie)
	res, err := s.do(ctx, http.MethodGet, "/api/v1/me", "", jar, nil)
	if err != nil {
		return "", nil, err
	}
	if res.status != http.StatusOK {
		return "", nil, fmt.Errorf("%s GET /api/v1/me: %d %s", s.name, res.status, truncate(string(res.body), 200))
	}
	var me struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(res.body, &me); err != nil || me.CSRFToken == "" {
		return "", nil, fmt.Errorf("%s GET /api/v1/me has no csrf_token", s.name)
	}
	jar.update(res.header)
	return me.CSRFToken, jar, nil
}

func (s *side) send(ctx context.Context, c Case, body, token string, jar cookieJar) (response, error) {
	headers := map[string]string{"X-CSRF-Token": token}
	for name, value := range c.Headers {
		headers[name] = value
	}
	return s.do(ctx, c.Method, c.Path, body, jar.without(c.DropCookies), headers)
}

func (s *side) do(ctx context.Context, method, path, body string, jar cookieJar, headers map[string]string) (response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, strings.NewReader(body))
	if err != nil {
		return response{}, err
	}
	req.Host = s.host
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "http://"+s.host)
	req.Header.Set("Cookie", jar.header())
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	started := time.Now()
	res, err := s.client.Do(req)
	if err != nil {
		return response{}, fmt.Errorf("%s %s %s: %w", s.name, method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return response{}, fmt.Errorf("%s %s %s: read body: %w", s.name, method, path, err)
	}
	return response{status: res.StatusCode, header: res.Header, body: data, started: started, ended: time.Now()}, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// cookieJar is the Cookie header as name=value pairs, in order.
type cookieJar []*http.Cookie

func parseCookieHeader(header string) cookieJar {
	cookies, err := http.ParseCookie(header)
	if err != nil {
		var jar cookieJar
		for _, part := range strings.Split(header, ";") {
			name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
			if name != "" {
				jar = append(jar, &http.Cookie{Name: name, Value: value})
			}
		}
		return jar
	}
	return cookies
}

func (j cookieJar) header() string {
	parts := make([]string, len(j))
	for i, c := range j {
		parts[i] = c.Name + "=" + c.Value
	}
	return strings.Join(parts, "; ")
}

// without is the jar minus the named cookies.
func (j cookieJar) without(names []string) cookieJar {
	kept := cookieJar{}
	for _, c := range j {
		if !slices.Contains(names, c.Name) {
			kept = append(kept, c)
		}
	}
	return kept
}

// update applies the response's Set-Cookie headers, as a browser would.
func (j *cookieJar) update(header http.Header) {
	for _, set := range (&http.Response{Header: header}).Cookies() {
		kept := (*j)[:0]
		for _, c := range *j {
			if c.Name != set.Name {
				kept = append(kept, c)
			}
		}
		*j = kept
		if set.MaxAge >= 0 && (set.Expires.IsZero() || set.Expires.After(time.Now())) {
			*j = append(*j, &http.Cookie{Name: set.Name, Value: set.Value})
		}
	}
}
