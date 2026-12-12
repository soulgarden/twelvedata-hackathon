package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
	"github.com/soulgarden/twelvedata-hackathon/app/marketdata/repository"
)

func TestFakeEarnings(t *testing.T) {
	dir := os.Getenv("EVAL_DIR")
	if dir == "" {
		t.Skip("set EVAL_DIR to the organizer evals directory")
	}
	data, err := os.ReadFile(filepath.Join(dir, "public_candles.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Earnings map[string]json.RawMessage }
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	m := newFakeMarket(t, dir)
	now := time.Now()
	request := func(method, path, key string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "apikey "+key)
		w := httptest.NewRecorder()
		m.serveRESTAt(w, r, now)
		if w.Code != status || w.Header().Get("Api-Credits-Used") != "1" || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s %s: got %d %v, want %d and one credit", method, path, w.Code, w.Header(), status)
		}
		return w.Body.Bytes()
	}
	for _, symbol := range []string{"AAPL", "MSFT"} {
		want := fixture.Earnings[symbol]
		got := request("GET", "/earnings?symbol="+symbol+"&format=JSON", syntheticAPIKey, http.StatusOK)
		if !bytes.Equal(got, want) {
			t.Errorf("%s earnings response differs from the fixture", symbol)
		}
	}
	var series struct{ Meta struct{ Type string } }
	body := request("GET", "/time_series?symbol=SPY&interval=1day", syntheticAPIKey, http.StatusOK)
	if json.Unmarshal(body, &series) != nil || series.Meta.Type != "ETF" {
		t.Fatal("SPY must be identified as an ETF")
	}
	m.checkEarnings(t)

	// Probe the fake directly only after checking the expected engine traffic.
	var spy struct {
		Earnings []struct {
			Surprise float64 `json:"surprise_prc"`
		}
	}
	body = request("GET", "/earnings?symbol=SPY", syntheticAPIKey, http.StatusOK)
	if json.Unmarshal(body, &spy) != nil || len(spy.Earnings) == 0 || spy.Earnings[0].Surprise <= 0 {
		t.Fatal("synthetic SPY earnings must satisfy the F03 comparison")
	}
	if len(m.faults) != 0 {
		t.Fatal(m.faults)
	}
	request("GET", "/earnings?symbol=AAPL", "", http.StatusUnauthorized)
	request("POST", "/earnings?symbol=AAPL", syntheticAPIKey, http.StatusBadRequest)
	for _, query := range []string{"", "symbol=UNKNOWN", "symbol=AAPL&symbol=MSFT", "symbol=AAPL&interval=1day", "symbol=AAPL&format=CSV"} {
		request("GET", "/earnings?"+query, syntheticAPIKey, http.StatusBadRequest)
	}
	if len(m.faults) != 7 || m.served["/earnings AAPL"] != 1 {
		t.Fatalf("unexpected accounting: faults %v, served %v", m.faults, m.served)
	}
	minute := now.Unix() / 60
	if m.credits[minute] != 11 {
		t.Fatalf("charged %d credits for 11 attempts", m.credits[minute])
	}
	m.credits[minute] = 609
	request("GET", "/time_series?symbol=AAPL&interval=1day", syntheticAPIKey, http.StatusOK)
	request("GET", "/earnings?symbol=AAPL", syntheticAPIKey, http.StatusTooManyRequests)
	now = now.Add(time.Minute)
	request("GET", "/earnings?symbol=AAPL", syntheticAPIKey, http.StatusOK)
}

func TestOrganizerModes(t *testing.T) {
	now := time.Now()
	until := now.Add(time.Hour)
	cases := publicCases{ValidUntil: until}
	for _, tc := range []struct {
		only                  string
		restart, fundamentals bool
	}{
		{allSections, true, true},
		{legacySections, true, false},
		{"daily", false, false},
		{"fundamentals", false, true},
		{"stream", true, false},
	} {
		p, err := selectChecks(tc.only, cases, now)
		if err != nil || p.only != tc.only || p.includes("stream") != tc.restart || p.includes("fundamentals") != tc.fundamentals {
			t.Errorf("mode %q: %+v, %v", tc.only, p, err)
		}
	}
	for _, only := range []string{"", "daily,stream", "unknown"} {
		if _, err := selectChecks(only, cases, now); err == nil {
			t.Errorf("accepted invalid mode %q", only)
		}
	}
	for _, only := range []string{"daily", "fundamentals"} {
		if _, err := selectChecks(only, cases, until); err == nil {
			t.Errorf("accepted expired %s", only)
		}
	}
	p, err := selectChecks(allSections, cases, until)
	if err != nil || p.only != "validation,crud,stream" || !p.includes("stream") || p.includes("fundamentals") {
		t.Fatalf("expired suite: %+v, %v", p, err)
	}
}

func TestFundamentalsSummary(t *testing.T) {
	now := time.Now()
	until := now.Add(time.Hour)
	cases := publicCases{ValidUntil: until}
	const out = "\n  [PASS] F01 gate\n  [PASS] F02 fields\n  [PASS] F03 ETF\n\nSummary\n  reachability 1/1\n  fundamentals 3/3\n"
	const scored = "  Level 1 (Daily data): pass, 10/10\n  Level 2 (Stream): pass, 15/15\n"
	for _, only := range []string{"fundamentals", allSections} {
		plan, err := selectChecks(only, cases, now)
		if err != nil {
			t.Fatal(err)
		}
		report := out
		if only == allSections {
			report += scored
		}
		if err := plan.verify(report, nil, now); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{
			strings.Replace(report, "3/3", "2/3", 1),
			strings.Replace(report, "3/3", "3/30", 1),
			strings.Replace(report, "F03", "F02", 1),
			strings.Replace(report, "Summary", "No summary", 1),
			"\n  fundamentals 3/3\nSummary\n" + scored,
		} {
			if plan.verify(bad, nil, now) == nil {
				t.Errorf("accepted invalid %s result %q", only, bad)
			}
		}
		if plan.verify(report, errors.New("exit status 1"), now) == nil || plan.verify(report, nil, until) == nil {
			t.Errorf("accepted failed or expired %s run", only)
		}
	}
}

func TestFundamentalsWindow(t *testing.T) {
	dir := os.Getenv("EVAL_DIR")
	if dir == "" {
		t.Skip("set EVAL_DIR to the organizer evals directory")
	}
	cases := readPublicCases(t, dir)
	daily := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	stocks := daily.Add(24 * time.Hour)
	const mixed = "validation,crud,fundamentals,stream"
	const stream = "validation,crud,stream"
	for _, tc := range []struct {
		only  string
		at    time.Time
		want  string
		until time.Time
	}{
		{allSections, daily.Add(-1), allSections, daily},
		{allSections, daily, mixed, stocks},
		{allSections, stocks.Add(-1), mixed, stocks},
		{allSections, stocks, stream, time.Time{}},
		{"fundamentals", daily.Add(-1), "fundamentals", stocks},
		{"fundamentals", daily, "fundamentals", stocks},
		{"fundamentals", stocks, "", time.Time{}},
		{"daily", daily.Add(-1), "daily", daily},
		{"daily", daily, "", time.Time{}},
		{legacySections, daily, stream, time.Time{}},
		{"stream", stocks, "stream", time.Time{}},
	} {
		p, err := selectChecks(tc.only, cases, tc.at)
		if (err != nil) != (tc.want == "") || p.only != tc.want || !p.validUntil.Equal(tc.until) || (p.f03.ID == "F03") != p.includes("fundamentals") {
			t.Errorf("%s at %s: got %s until %s, F03=%q, err=%v", tc.only, tc.at, p.only, p.validUntil, p.f03.ID, err)
		}
	}
	p, err := selectChecks(allSections, cases, daily)
	if err != nil {
		t.Fatal(err)
	}
	const l2 = "\nSummary\n  Level 2 (Stream): pass, 15/15\n"
	const full = "\n  [PASS] F01 gate\n  [PASS] F02 fields\n  [PASS] F03 ETF\n" + l2 + "  fundamentals 3/3\n"
	if p.verify(l2, nil, daily) == nil || p.verify(full, nil, daily) != nil || p.verify(full, nil, stocks) == nil ||
		p.verify(strings.Replace(full, "Level 2", "Level 1", 1), nil, daily) == nil {
		t.Error("mixed suite must require both F01-F03 and L2 before stock expiry")
	}
	if restartChecks.verify("\nSummary\n  Level 3 (Restart): pass\n", nil, stocks) != nil || restartChecks.includes("fundamentals") {
		t.Error("restart must be independent of fundamentals")
	}
	other := cases
	other.ValidNote = ""
	if !other.fundamentalsUntil().Equal(daily) {
		t.Error("extended a fixture without the organizer note")
	}
	cases.Fundamentals[0].Rule = json.RawMessage(`{"symbols":["BTC/USD"]}`)
	if !cases.fundamentalsUntil().Equal(daily) {
		t.Error("extended a non-stock fixture")
	}
}

type fixtureRuleStore struct {
	engine.Store
	rules map[string]engine.Rule
}

func (s fixtureRuleStore) Get(_ context.Context, _, id string) (engine.Rule, error) {
	rule, ok := s.rules[id]
	if !ok {
		return engine.Rule{}, engine.ErrNotFound
	}
	return rule, nil
}

type fixtureBudget struct{}

func (fixtureBudget) TakeCredit(context.Context) (time.Duration, error) { return 0, nil }
func (fixtureBudget) BlockCredits(context.Context) error                { return nil }

// Check the first backtest response from the real handler, independently
// of the runner's permissive empty-result parsing and the subsequent replay.
func TestFundamentalsBacktestHandler(t *testing.T) {
	dir := os.Getenv("EVAL_DIR")
	if dir == "" {
		t.Skip("set EVAL_DIR to the organizer evals directory")
	}
	m := newFakeMarket(t, dir)
	daily := repository.NewDaily(m.restURL, syntheticAPIKey, nil, fixtureBudget{})
	t.Cleanup(daily.Close)
	cases := readPublicCases(t, dir).Fundamentals
	store := fixtureRuleStore{rules: make(map[string]engine.Rule)}
	for _, f := range cases {
		var rule engine.Rule
		if err := json.Unmarshal(f.Rule, &rule); err != nil {
			t.Fatal(err)
		}
		store.rules[f.ID] = rule
	}
	if _, ok := store.rules["F03"]; !ok {
		t.Fatal("missing F03")
	}
	h := controller.New(service.NewWithDaily(store, daily))
	for _, f := range cases {
		r := httptest.NewRequest("GET", "/users/test/rules/"+f.ID+"/backtest?days="+strconv.Itoa(f.Days), nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var body map[string][]json.RawMessage
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil ||
			len(body) != 1 || body["alerts"] == nil || len(body["alerts"]) != len(f.Expected) {
			t.Errorf("%s: expected HTTP 200 with %d alerts, got %d: %s", f.ID, len(f.Expected), w.Code, w.Body)
		}
	}
	m.checkEarnings(t)
	m.report(t, &strings.Builder{})
}

func TestF03Response(t *testing.T) {
	f := fundamentalCase{ID: "F03", Rule: json.RawMessage(`{"symbols":["SPY"],"name":"custom"}`), Days: 17, Expected: []json.RawMessage{}}
	if checkF03(t, "http://127.0.0.1:0", fundamentalCase{}) == nil {
		t.Error("accepted missing F03")
	}
	for _, tc := range []struct {
		status int
		body   string
		ok     bool
	}{
		{200, `{ "alerts": [ ] }`, true},
		{200, `{"error":"unavailable"}`, false},
		{200, `{"alerts":[],"error":"failed"}`, false},
		{200, `null`, false},
		{200, `{}`, false},
		{200, `[]`, false},
		{200, `{"alerts":null}`, false},
		{200, `{"alerts":"[]"}`, false},
		{200, `{"alerts":{}}`, false},
		{200, `{"alerts":[{}]}`, false},
		{200, `{"alerts":[]} null`, false},
		{503, `{"alerts":[]}`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/users/f03-") {
				t.Errorf("unexpected user path %s", r.URL.Path)
			}
			if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/rules") {
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, f.Rule) {
					t.Errorf("wrong F03 rule: %s (%v)", body, err)
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{"rule_id":"test-id"}`)
				return
			}
			if r.Method != "GET" || !strings.HasSuffix(r.RequestURI, "/rules/test-id/backtest?days=17") {
				t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			}
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		err := checkF03(t, server.URL, f)
		server.Close()
		if (err == nil) != tc.ok {
			t.Errorf("F03 HTTP %d %s: %v", tc.status, tc.body, err)
		}
	}
}
