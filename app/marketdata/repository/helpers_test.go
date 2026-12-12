package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testKey    = "synthetic-test-key-0000"
	authHeader = "apikey " + testKey
	nyZone     = "America/New_York"
)

// Synthetic metadata shaped like provider responses.
var (
	stockMeta = map[string]any{
		"symbol": "AAPL", "interval": "1day", "currency": "USD",
		"exchange_timezone": nyZone, "exchange": "NASDAQ", "mic_code": "XNGS", "type": "Common Stock",
	}
	cryptoMeta = map[string]any{
		"symbol": "BTC/USD", "interval": "1day", "currency_base": "Bitcoin", "currency_quote": "US Dollar",
		"exchange": "Coinbase Pro", "exchange_timezone": "UTC", "type": "Digital Currency",
	}
	forexMeta = map[string]any{
		"symbol": "EUR/USD", "interval": "1day", "currency_base": "Euro", "currency_quote": "US Dollar",
		"type": "Physical Currency",
	}
	// Closes from the organizer's public fixture, oldest first.
	aaplRows = [][2]string{
		{"2026-12-04", "345.87"}, {"2026-12-07", "349.45999"}, {"2026-12-08", "354.04999"},
		{"2026-12-09", "352.26999"}, {"2026-12-10", "341.42999"}, {"2026-12-11", "338.64999"},
	}
	aaplRSI = []string{"46.8661", "50.83153", "55.41325", "53.33754", "42.81846", "40.60667"}
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

type fakeBudget struct {
	mu     sync.Mutex
	waits  []time.Duration
	err    error
	takes  int
	blocks int
}

func (b *fakeBudget) TakeCredit(context.Context) (time.Duration, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.takes++
	if b.err != nil {
		return 0, b.err
	}
	if len(b.waits) == 0 {
		return 0, nil
	}
	wait := b.waits[0]
	b.waits = b.waits[1:]
	return wait, nil
}

func (b *fakeBudget) BlockCredits(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blocks++
	return nil
}

func (b *fakeBudget) counts() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.takes, b.blocks
}

type reply struct {
	status int
	body   string
}

// provider is a synthetic Twelve Data server keyed by endpoint.
type provider struct {
	t       *testing.T
	mu      sync.Mutex
	replies map[string]reply
	hits    map[string]int
	queries map[string]url.Values
	gate    chan struct{}
	server  *httptest.Server
}

func newProvider(t *testing.T) *provider {
	p := &provider{t: t, replies: map[string]reply{}, hits: map[string]int{}, queries: map[string]url.Values{}}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	return p
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != authHeader || r.URL.Query().Has("apikey") {
		p.t.Errorf("credentials must travel only in the Authorization header")
	}
	endpoint := strings.TrimPrefix(r.URL.Path, "/")
	p.mu.Lock()
	p.hits[endpoint]++
	p.queries[endpoint] = r.URL.Query()
	answer, ok := p.replies[endpoint]
	gate := p.gate
	p.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if !ok {
		answer = reply{http.StatusNotFound, `{"code":404,"message":"not found","status":"error"}`}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(answer.status)
	_, _ = w.Write([]byte(answer.body))
}

func (p *provider) set(endpoint, body string) {
	p.setStatus(endpoint, http.StatusOK, body)
}

func (p *provider) setStatus(endpoint string, status int, body string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replies[endpoint] = reply{status, body}
}

func (p *provider) hit(endpoint string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits[endpoint]
}

func (p *provider) total() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, v := range p.hits {
		n += v
	}
	return n
}

func (p *provider) query(endpoint string) url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.queries[endpoint]
}

type fixture struct {
	provider *provider
	budget   *fakeBudget
	clock    *testClock
	daily    *Daily
}

func newFixture(t *testing.T, now string) *fixture {
	t.Helper()
	p := newProvider(t)
	f := &fixture{provider: p, budget: &fakeBudget{}, clock: &testClock{now: mustTime(t, now)}}
	f.daily = NewDaily(p.server.URL, testKey, p.server.Client(), f.budget)
	t.Cleanup(f.daily.Close)
	f.daily.now = f.clock.Now
	return f
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// seriesBody renders oldest-first rows newest first, like the provider.
func seriesBody(t *testing.T, m map[string]any, rows [][2]string) string {
	values := make([]map[string]any, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		values = append(values, map[string]any{
			"datetime": rows[i][0], "open": rows[i][1], "high": rows[i][1],
			"low": rows[i][1], "close": rows[i][1], "volume": "1000",
		})
	}
	return render(t, m, values)
}

// indicatorBody renders oldest-first rows newest first with indicator metadata.
func indicatorBody(t *testing.T, m map[string]any, name string, rows []map[string]any) string {
	withIndicator := map[string]any{"indicator": map[string]any{"name": name, "series_type": "close"}}
	for k, v := range m {
		withIndicator[k] = v
	}
	values := make([]map[string]any, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		values = append(values, rows[i])
	}
	return render(t, withIndicator, values)
}

func render(t *testing.T, m map[string]any, values []map[string]any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"meta": m, "values": values, "status": "ok"})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// lineRows builds indicator rows for dates with one line. Nil values are omitted.
func lineRows(dates []string, line string, values []any) []map[string]any {
	rows := make([]map[string]any, len(dates))
	for i, date := range dates {
		rows[i] = map[string]any{"datetime": date}
		if values[i] != nil {
			rows[i][line] = values[i]
		}
	}
	return rows
}

func datesOf(rows [][2]string) []string {
	dates := make([]string, len(rows))
	for i, r := range rows {
		dates[i] = r[0]
	}
	return dates
}

func anyStrings(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// earlierSessions extends the price history without extending the replay
// window or assuming the first indicator row is the first trading day.
func earlierSessions(t *testing.T, rows [][2]string, count int) [][2]string {
	t.Helper()
	return earlierDates(t, rows, count, true)
}

func earlierDates(t *testing.T, rows [][2]string, count int, weekdaysOnly bool) [][2]string {
	t.Helper()
	date, err := time.Parse(time.DateOnly, rows[0][0])
	if err != nil {
		t.Fatal(err)
	}
	prefix := make([][2]string, count)
	for i := count - 1; i >= 0; i-- {
		date = date.AddDate(0, 0, -1)
		for weekdaysOnly && (date.Weekday() == time.Saturday || date.Weekday() == time.Sunday) {
			date = date.AddDate(0, 0, -1)
		}
		prefix[i] = [2]string{date.Format(time.DateOnly), "332"}
	}
	return append(prefix, rows...)
}
