package exchangerates

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guusli/visst/server/internal/balance"
)

func testProvider(url string) (*Frankfurter, *[]time.Duration) {
	var slept []time.Duration
	p := NewFrankfurter(url)
	p.Sleep = func(d time.Duration) { slept = append(slept, d) }
	p.LookupEnv = func(string) (string, bool) { return "", false }
	return p, &slept
}

func TestFetchExchangeRatesRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/rates" || r.URL.RawQuery != "base=EUR&from=2026-01-01&quotes=USD&to=2026-01-03" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("request %s?%s accept=%s", r.URL.Path, r.URL.RawQuery, r.Header.Get("Accept"))
		}
		w.Write([]byte(`[{"date":"2026-01-03","quote":"USD","rate":1.2},{"date":"2026-01-01","quote":"USD","rate":"1.1"},{"date":"2026-01-02","quote":"GBP","rate":0.8}]`))
	}))
	defer server.Close()
	p, _ := testProvider(server.URL + "/v2")
	rates, err := p.FetchExchangeRates(context.Background(), "eur", "US-D", balance.NewDate(2026, 1, 1), balance.NewDate(2026, 1, 3))
	if err != nil {
		t.Fatal(err)
	}
	if len(rates) != 2 || rates[0].Rate != 1.1 || rates[1].Rate != 1.2 || rates[0].Date.String() != "2026-01-01" {
		t.Fatalf("rates %+v", rates)
	}
}

func TestHTTPErrorsAreNotRetried(t *testing.T) {
	for status, rateLimited := range map[int]bool{429: true, 500: false, 404: false} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(status)
		}))
		p, slept := testProvider(server.URL)
		_, err := p.FetchExchangeRate(context.Background(), "EUR", "USD", balance.NewDate(2026, 1, 1))
		server.Close()
		providerErr, ok := err.(*ProviderError)
		if !ok || providerErr.RateLimited != rateLimited || providerErr.Unreachable || calls.Load() != 1 || len(*slept) > 1 {
			t.Errorf("%d: %v calls=%d slept=%v", status, err, calls.Load(), *slept)
		}
	}
}

func TestTimeoutsAndFailedConnectionsAreRetried(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			time.Sleep(300 * time.Millisecond)
		}
		w.Write([]byte(`{"date":"2025-12-31","base":"EUR","quote":"USD","rate":1.05}`))
	}))
	defer server.Close()
	p, slept := testProvider(server.URL)
	p.Timeout = 100 * time.Millisecond
	rate, err := p.FetchExchangeRate(context.Background(), "EUR", "USD", balance.NewDate(2026, 1, 1))
	if err != nil || rate.Rate != 1.05 || rate.Date.String() != "2025-12-31" || calls.Load() != 3 {
		t.Fatalf("rate %+v err %v calls %d", rate, err, calls.Load())
	}
	if len(*slept) != 2 || (*slept)[0] < 500*time.Millisecond || (*slept)[0] > 750*time.Millisecond ||
		(*slept)[1] < time.Second || (*slept)[1] > 1250*time.Millisecond {
		t.Fatalf("waits %v (0.5 s, then 1 s, each plus up to a quarter second)", *slept)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + listener.Addr().String()
	listener.Close()
	p, slept = testProvider(closed)
	_, err = p.FetchExchangeRates(context.Background(), "EUR", "USD", balance.NewDate(2026, 1, 1), balance.NewDate(2026, 1, 2))
	if providerErr, ok := err.(*ProviderError); !ok || !providerErr.Unreachable || len(*slept) != 3 {
		t.Fatalf("refused: %v waits %v", err, *slept)
	}
}

func TestUnexpectedAnswers(t *testing.T) {
	for _, body := range []string{`not json`, `[]`, `{"rate":null}`, `{"rate":1,"date":"soon"}`, `{"rate":true,"date":"2026-01-01"}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		p, _ := testProvider(server.URL)
		if _, err := p.FetchExchangeRate(context.Background(), "EUR", "USD", balance.NewDate(2026, 1, 1)); err == nil {
			t.Errorf("%s: no error", body)
		}
		server.Close()
	}
	p, _ := testProvider("http://127.0.0.1:9")
	rate, err := p.FetchExchangeRate(context.Background(), "usd", "USD", balance.NewDate(2026, 1, 1))
	if err != nil || rate.Rate != 1 {
		t.Fatalf("same currency: %+v %v", rate, err)
	}
}

func TestMinRequestIntervalIsStrict(t *testing.T) {
	p := NewFrankfurter("http://127.0.0.1:9")
	p.LookupEnv = func(string) (string, bool) { return "fast", true }
	if _, err := p.FetchExchangeRate(context.Background(), "EUR", "USD", balance.NewDate(2026, 1, 1)); err == nil {
		t.Fatal("an invalid FRANKFURTER_MIN_REQUEST_INTERVAL must fail the lookup")
	}
}
