package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/jobqueue"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// runGo runs the steps against Go's copy: in this process (perform_now,
// the queue's due jobs, request_cancel!), or, with -go-url, through the Go
// server, whose runner runs the jobs.
func (c *comparison) runGo(ctx context.Context, steps []Step, jar cookieJar, token string) ([]string, error) {
	var notes []string
	var holder *pgxpool.Conn
	defer func() {
		if holder != nil {
			holder.Exec(context.Background(), `SELECT pg_advisory_unlock_all()`)
			holder.Release()
		}
	}()
	for i, step := range steps {
		var err error
		var note string
		switch {
		case step.Perform != "":
			err = c.worker.PerformNow(ctx, jobqueue.NewJob{
				Class: jobqueue.SyncJobClass, Queue: "high_priority", Args: jobqueue.SyncJobArgs{SyncID: step.Perform}, Timezone: "UTC",
			})
		case step.PerformCategorize != "":
			err = c.performNow(ctx, jobqueue.CategorizeTransactionsJobClass, "medium_priority", railsjobs.Record("Family", step.PerformCategorize))
		case step.PerformAutoCategorize != nil:
			err = c.performNow(ctx, jobqueue.AutoCategorizeJobClass, "low_priority",
				railsjobs.Record("Family", step.PerformAutoCategorize.Family), step.PerformAutoCategorize.IDs)
		case step.PerformJob != nil:
			err = c.performJob(ctx, step.PerformJob)
		case step.PerformQueued:
			err = c.runQueued(ctx, false)
		case step.RunScheduled:
			err = c.runQueued(ctx, true)
		case step.GoWorker:
			err = c.runQueued(ctx, false)
		case step.Enqueue != "":
			err = c.router.EnqueueSyncJob(ctx, step.Enqueue, "UTC")
		case step.ScheduleEntrySync != "":
			err = c.scheduleEntrySync(ctx, step.ScheduleEntrySync)
		case step.ImportMarketData != nil:
			err = c.worker.PerformNow(ctx, jobqueue.NewJob{
				Class: jobqueue.ImportMarketDataJobClass, Queue: "scheduled", Timezone: "UTC",
				Args: jobqueue.ImportMarketDataJobArgs{Mode: step.ImportMarketData.Mode, ClearCache: step.ImportMarketData.ClearCache},
			})
		case step.EnqueueImportMarketData != nil:
			err = c.router.EnqueueImportMarketDataJob(ctx, jobqueue.ImportMarketDataJobArgs{
				Mode: step.EnqueueImportMarketData.Mode, ClearCache: step.EnqueueImportMarketData.ClearCache,
			}, "UTC")
		case len(step.RefreshRates) > 0:
			err = c.refreshRates(ctx, step.RefreshRates)
		case step.Cancel != "":
			note, err = c.cancel(ctx, i, step.Cancel)
		case step.SQL != "":
			_, err = c.golang.pool.Exec(ctx, step.SQL)
		case step.HoldLock != nil:
			if holder == nil {
				if holder, err = c.golang.pool.Acquire(ctx); err != nil {
					return notes, err
				}
			}
			_, err = holder.Exec(ctx, `SELECT pg_advisory_lock($1)`, syncs.ExecutionLockKey(step.HoldLock.Type, step.HoldLock.ID))
		case step.ReleaseLocks:
			if holder != nil {
				_, err = holder.Exec(ctx, `SELECT pg_advisory_unlock_all()`)
			}
		case step.Request != nil:
			note, err = c.send(ctx, c.golang, step.Request, jar, token)
			if err == nil && c.opts.goURL != "" {
				err = c.waitForServerJobs(ctx)
			}
		}
		if err != nil {
			if step.Request != nil || step.SQL != "" || step.HoldLock != nil {
				return notes, err
			}
			notes = append(notes, fmt.Sprintf("step %d raised %v", i, err))
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	return notes, nil
}

// performNow is perform_now of a job Go's queue runs, in UTC as the Rails
// runner's.
func (c *comparison) performNow(ctx context.Context, class, queue string, args ...any) error {
	jobArgs, err := jobqueue.ArgsFromRails(class, args)
	if err != nil {
		return err
	}
	return c.worker.PerformNow(ctx, jobqueue.NewJob{Class: class, Queue: queue, Args: jobArgs, Timezone: "UTC"})
}

// performJob is ActiveJob::Base.execute of the job's payload.
func (c *comparison) performJob(ctx context.Context, step *JobStep) error {
	queue, ok := railsjobs.QueueFor(step.Class)
	if !ok {
		return fmt.Errorf("no queue known for %s", step.Class)
	}
	var args []any
	if step.Family != "" {
		args = append(args, railsjobs.Record("Family", step.Family))
	}
	timezone := step.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	jobArgs, err := jobqueue.ArgsFromRails(step.Class, args)
	if err != nil {
		return err
	}
	return c.worker.PerformNow(ctx, jobqueue.NewJob{Class: step.Class, Queue: queue, Args: jobArgs, Timezone: timezone})
}

// refreshRates is ExchangeRate::BalanceRefresh.enqueue for the stored
// rates, with their created_at as stored_at.
func (c *comparison) refreshRates(ctx context.Context, keys []RateKey) error {
	var rates []exchangerates.StoredRate
	for _, key := range keys {
		rows, err := c.golang.pool.Query(ctx, `SELECT from_currency, to_currency, date, created_at FROM exchange_rates
			WHERE from_currency = $1 AND to_currency = $2 AND date = `+key.Date+` ORDER BY id`, key.From, key.To)
		if err != nil {
			return err
		}
		for rows.Next() {
			var rate exchangerates.StoredRate
			var date, created time.Time
			if err := rows.Scan(&rate.From, &rate.To, &date, &created); err != nil {
				rows.Close()
				return err
			}
			rate.Date = balance.DateIn(date, time.UTC)
			rate.StoredAt, rate.Zone = created.UTC(), time.UTC
			rates = append(rates, rate)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return c.router.EnqueueExchangeRateBalanceRefreshJob(ctx, rates, "UTC")
}

func (c *comparison) cancel(ctx context.Context, step int, syncID string) (string, error) {
	conn, err := c.golang.pool.Acquire(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()
	cancelled, err := c.runner.RequestCancel(ctx, conn.Conn(), syncID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("step %d cancel returned %v", step, cancelled), nil
}

// runQueued runs Go's due jobs (all of them with scheduled), in this process
// or, with -go-url, by waiting for the server's runner.
func (c *comparison) runQueued(ctx context.Context, scheduled bool) error {
	if scheduled {
		if _, err := c.golang.pool.Exec(ctx, `UPDATE go_jobs.jobs SET run_at = now() WHERE status = 'queued' AND run_at > now()`); err != nil {
			return err
		}
	}
	// A job enqueued just now is stamped with this host's clock, which may
	// run a little ahead of the database's now().
	if _, err := c.golang.pool.Exec(ctx, `UPDATE go_jobs.jobs SET run_at = now()
		WHERE status = 'queued' AND run_at > now() AND run_at < now() + interval '2 seconds'`); err != nil {
		return err
	}
	if c.opts.goURL != "" {
		return c.waitForServerJobs(ctx)
	}
	_, err := c.worker.RunReady(ctx)
	return err
}

// waitForServerJobs waits until the Go server's runner has run every due
// job.
func (c *comparison) waitForServerJobs(ctx context.Context) error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		var pending bool
		err := c.golang.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM go_jobs.jobs
			WHERE status = 'running' OR (status = 'queued' AND run_at <= now()))`).Scan(&pending)
		if err != nil {
			return err
		}
		if !pending {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the Go server's runner did not run its jobs within 60 s (is it running with GO_JOBS=1?)")
}

// cookieJar is a Cookie header's pairs, in order.
type cookieJar []*http.Cookie

func (j cookieJar) header() string {
	parts := make([]string, len(j))
	for i, cookie := range j {
		parts[i] = cookie.Name + "=" + cookie.Value
	}
	return strings.Join(parts, "; ")
}

func (j *cookieJar) update(header http.Header) {
	for _, set := range (&http.Response{Header: header}).Cookies() {
		kept := (*j)[:0]
		for _, cookie := range *j {
			if cookie.Name != set.Name {
				kept = append(kept, cookie)
			}
		}
		*j = kept
		if set.MaxAge >= 0 && (set.Expires.IsZero() || set.Expires.After(time.Now())) {
			*j = append(*j, &http.Cookie{Name: set.Name, Value: set.Value})
		}
	}
}

// signIn reads the CSRF token on each server, for scenarios with request
// steps, then empties the Redis DBs again.
func (c *comparison) signIn(ctx context.Context, scenario Scenario) (map[string]cookieJar, map[string]string, error) {
	jars, tokens := map[string]cookieJar{}, map[string]string{}
	needed := false
	for _, step := range scenario.Steps {
		needed = needed || step.Request != nil
	}
	if !needed {
		return jars, tokens, nil
	}
	if c.opts.cookie == "" || c.opts.goURL == "" {
		return nil, nil, errors.New("request steps need -cookie and -go-url")
	}
	raw, err := os.ReadFile(c.opts.cookie)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range c.sides() {
		jar, err := http.ParseCookie(strings.TrimSpace(string(raw)))
		if err != nil {
			return nil, nil, fmt.Errorf("cookie file: %w", err)
		}
		j := cookieJar(jar)
		status, body, header, err := c.do(ctx, s, http.MethodGet, "/api/v1/me", "", j, nil)
		if err != nil {
			return nil, nil, err
		}
		var me struct {
			CSRFToken string `json:"csrf_token"`
		}
		if status != http.StatusOK || json.Unmarshal(body, &me) != nil || me.CSRFToken == "" {
			return nil, nil, fmt.Errorf("%s GET /api/v1/me: %d", s.name, status)
		}
		j.update(header)
		jars[s.name], tokens[s.name] = j, me.CSRFToken
		if err := s.redis.FlushDB(ctx).Err(); err != nil {
			return nil, nil, err
		}
	}
	return jars, tokens, nil
}

func (c *comparison) send(ctx context.Context, s *side, request *Request, jar cookieJar, token string) (string, error) {
	body := ""
	if request.Body != nil {
		data, err := json.Marshal(request.Body)
		if err != nil {
			return "", err
		}
		body = string(data)
	}
	status, _, _, err := c.do(ctx, s, request.Method, request.Path, body, jar, map[string]string{"X-CSRF-Token": token})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s answered %d", request.Method, request.Path, status), nil
}

func (c *comparison) do(ctx context.Context, s *side, method, path, body string, jar cookieJar, headers map[string]string) (int, []byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.url+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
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
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%s %s %s: %w", s.name, method, path, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return 0, nil, nil, err
	}
	if s == c.golang && res.Header.Get("X-Runtime") != "" {
		return 0, nil, nil, fmt.Errorf("go %s %s was answered by Rails", method, path)
	}
	return res.StatusCode, data, res.Header, nil
}

// scheduleEntrySync is EntryScheduledSyncJob.schedule_for: an entry dated
// after today in the family's zone syncs its account at 00:05 that day.
func (c *comparison) scheduleEntrySync(ctx context.Context, entryID string) error {
	var accountID string
	var date time.Time
	var timezone *string
	err := c.golang.pool.QueryRow(ctx, `SELECT e.account_id, e.date, f.timezone FROM entries e
		JOIN accounts a ON a.id = e.account_id JOIN families f ON f.id = a.family_id WHERE e.id = $1`, entryID).Scan(&accountID, &date, &timezone)
	if err != nil {
		return err
	}
	zone := api.FamilyZone(timezone)
	now := time.Now().In(zone.Location)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if !date.After(today) {
		return nil
	}
	runAt := time.Date(date.Year(), date.Month(), date.Day(), 0, 5, 0, 0, zone.Location)
	return c.router.EnqueueEntryScheduledSyncJob(ctx, entryID, accountID, runAt, zone.Name)
}
