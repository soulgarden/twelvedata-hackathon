package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestLevels runs bin/engine against loopback fakes of the Twelve Data REST API
// and WebSocket, then the organizer's original runner through a SIGKILL restart.
// Only /time_series 1day adds synthetic prehistory before public_candles.json.
// SPY has a synthetic positive earnings surprise. Its ETF metadata must prevent a lookup.
// Stream prices come only from the fake WebSocket and follow a controlled scenario.
func TestLevels(t *testing.T) {
	const (
		levelsEnv     = "ENGINE_LEVELS"
		recoveryLimit = 30 * time.Second // L3: the live stream resumes within 30 s
		runnerBudget  = 10 * time.Minute
		restartBudget = 4 * time.Minute
	)
	if os.Getenv(levelsEnv) != "1" {
		t.Skip("run make check-levels to test L1-L3 and F01-F03 against local market fakes")
	}
	dsn := isolatedDatabaseURL(t)
	evalDir, err := filepath.Abs(os.Getenv("EVAL_DIR"))
	if err != nil || os.Getenv("EVAL_DIR") == "" {
		t.Fatal("set EVAL_DIR to the organizer evals directory")
	}
	logs := &engineLog{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("engine log tail:\n%s", logs.tail(32<<10))
		}
	})
	market := newFakeMarket(t, evalDir)
	report := &strings.Builder{}
	fmt.Fprintf(report, "1day /time_series only: %d synthetic closes before each fixture for warm-up depth\n", syntheticCloses)
	t.Cleanup(func() { // after the engine stops, also on failure
		market.report(t, report)
		t.Logf("levels breakdown:\n%s", report)
	})
	env := []string{"DATABASE_URL=" + dsn, "TWELVEDATA_API_KEY=" + syntheticAPIKey,
		"TWELVEDATA_REST_URL=" + market.restURL, "TWELVEDATA_WS_URL=" + market.wsURL}
	cmd, addr := startEngineWith(t, 0, "127.0.0.1:0", env, logs)
	engine := &levelsClient{t: t, base: "http://" + addr, http: http.Client{Timeout: 5 * time.Second}}
	user := "levels-" + strings.ToLower(rand.Text())

	// A rule on a symbol nobody streams yet must subscribe it and fire on WebSocket prices.
	const yen, yenLow, yenHigh = "USD/JPY", 149.5, 150.5
	market.setPrice(yen, yenLow)
	created := time.Now()
	yenRule := engine.createRule(user, yen, 150)
	subscribed := market.waitSubscribed(t, yen, created, recoveryLimit)
	fmt.Fprintf(report, "new subscription %s: subscribed %s after rule creation\n", yen, subscribed.Sub(created).Round(time.Millisecond))
	market.waitSent(t, yen, yenLow, subscribed, 2)
	if got := engine.alerts(user); len(got) != 0 {
		t.Fatalf("alert before the price crossed the threshold: %+v", got)
	}
	high := market.setPrice(yen, yenHigh)
	alerts := engine.waitAlerts(user, 1, time.Now().Add(15*time.Second))
	checkStreamAlert(t, report, alerts[0], yenRule, yen, yenHigh, high)
	low := market.setPrice(yen, yenLow)
	market.waitSent(t, yen, yenLow, low, 2)
	high = market.setPrice(yen, yenHigh)
	alerts = engine.waitAlerts(user, 2, time.Now().Add(15*time.Second))
	checkStreamAlert(t, report, alerts[1], yenRule, yen, yenHigh, high)

	// The original runner, unchanged, against the same engine.
	plan := planChecks(t, evalDir, allSections)
	if plan.includes("fundamentals") {
		fmt.Fprintln(report, "/earnings: AAPL and MSFT from public_candles.json, SPY must skip the synthetic positive surprise (ETF)")
	}
	only := plan.only
	state := filepath.Join(t.TempDir(), "state.json")
	out, err := runEvals(t.Context(), runnerBudget, evalDir, engine.base, "--only", only, "--save-state", state)
	t.Logf("organizer run --only %s:\n%s", only, out)
	fmt.Fprintf(report, "organizer run --only %s (%v):\n%s\n", only, exitStatus(err), runnerSummary(out))
	checkRunner(t, out, err, plan, engine.base)
	if plan.includes("fundamentals") {
		market.checkEarnings(t)
	}
	if info, err := os.Stat(state); err != nil || info.Size() == 0 {
		t.Fatal("the runner saved no stream state")
	}

	// SIGKILL only this engine and relaunch it on the same URL and schema.
	before := engine.alerts(user)
	old := market.activeSymbols()
	for _, symbol := range []string{"BTC/USD", "ETH/USD", "EUR/USD", yen} {
		if !slices.Contains(old, symbol) {
			t.Fatalf("%s is not subscribed before the restart: %v", symbol, old)
		}
	}
	killEngine(t, cmd)
	restarted := time.Now()
	_, _ = fmt.Fprintln(logs, "--- relaunch after SIGKILL ---")
	_, _ = startEngineWith(t, 0, addr, env, logs)
	fmt.Fprintf(report, "relaunch: listener after %s\n", time.Since(restarted).Round(time.Millisecond))
	type result struct {
		out string
		err error
	}
	afterRestart := make(chan result, 1)
	go func() {
		out, err := runEvals(t.Context(), restartBudget, evalDir, engine.base, "--after-restart", state)
		afterRestart <- result{out, err}
	}()

	resubscribed := market.waitResubscribed(t, old, restarted, recoveryLimit)
	slowest := time.Duration(0)
	for _, symbol := range old {
		slowest = max(slowest, resubscribed[symbol])
		fmt.Fprintf(report, "  resubscribed %-8s after %s\n", symbol, resubscribed[symbol].Round(time.Millisecond))
	}
	fmt.Fprintf(report, "relaunch: all %d old subscriptions restored after %s\n", len(old), slowest.Round(time.Millisecond))

	// The latched rule keeps its state: a still-high price repeats nothing.
	market.waitSent(t, yen, yenHigh, restarted, 3)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if got := engine.alerts(user); !reflect.DeepEqual(got, before) {
			t.Fatalf("alerts changed across the restart: %+v -> %+v", before, got)
		}
	}
	// The old subscription is live: falling below rearms, rising fires once.
	low = market.setPrice(yen, yenLow)
	market.waitSent(t, yen, yenLow, low, 2)
	high = market.setPrice(yen, yenHigh)
	alerts = engine.waitAlerts(user, 3, restarted.Add(recoveryLimit))
	fmt.Fprintf(report, "relaunch: old rule fired on a live WebSocket price %s after SIGKILL\n", time.Since(restarted).Round(time.Millisecond))
	checkStreamAlert(t, report, alerts[2], yenRule, yen, yenHigh, high)

	// A symbol first requested after the restart gets its own subscription.
	const aussie = "AUD/USD"
	high = market.setPrice(aussie, 0.71)
	created = time.Now()
	aussieRule := engine.createRule(user, aussie, 0.7)
	subscribed = market.waitSubscribed(t, aussie, created, recoveryLimit)
	fmt.Fprintf(report, "new subscription %s after relaunch: subscribed %s after rule creation\n", aussie, subscribed.Sub(created).Round(time.Millisecond))
	alerts = engine.waitAlerts(user, 4, time.Now().Add(15*time.Second))
	checkStreamAlert(t, report, alerts[3], aussieRule, aussie, 0.71, high)

	res := <-afterRestart
	t.Logf("organizer run --after-restart:\n%s", res.out)
	fmt.Fprintf(report, "organizer run --after-restart (%v):\n%s\n", exitStatus(res.err), runnerSummary(res.out))
	checkRunner(t, res.out, res.err, restartChecks, engine.base)
}

const (
	syntheticCloses = 20
	syntheticAPIKey = "synthetic-local"
	quotesPath      = "/v1/quotes/price"
	tickEvery       = 250 * time.Millisecond
)

// runEvals runs the organizer's run_evals.py unchanged in its own directory.
func runEvals(ctx context.Context, budget time.Duration, dir, base string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", append([]string{"-B", "run_evals.py",
		"--cases", "public_cases.json", "--url", base}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"NO_PROXY=*", "PYTHONUNBUFFERED=1"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

const (
	allSections    = "validation,crud,daily,fundamentals,stream"
	legacySections = "validation,crud,daily,stream"
)

type checkPlan struct {
	only       string
	want       []string
	validUntil time.Time
	f03        fundamentalCase
}

var restartChecks = checkPlan{want: []string{"Level 3 (Restart): pass"}}

func (p checkPlan) includes(section string) bool {
	return slices.Contains(strings.Split(p.only, ","), section)
}

type fundamentalCase struct {
	ID       string
	Rule     json.RawMessage
	Days     int
	Expected []json.RawMessage
}

type publicCases struct {
	ValidUntil   time.Time `json:"valid_until"`
	ValidNote    string    `json:"valid_note"`
	Fundamentals []fundamentalCase
}

// Only the published stock/ETF cases have a later cutoff than crypto and forex.
func (c publicCases) fundamentalsUntil() time.Time {
	const note = "crypto and forex windows shift at 00:00 UTC on Dec 13; stock windows on Dec 14"
	want := map[string][]string{"F01": {"AAPL", "MSFT"}, "F02": {"AAPL"}, "F03": {"SPY"}}
	if c.ValidNote != note || !c.ValidUntil.Equal(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)) || len(c.Fundamentals) != len(want) {
		return c.ValidUntil
	}
	for _, f := range c.Fundamentals {
		var rule struct{ Symbols []string }
		symbols, ok := want[f.ID]
		if !ok || f.Days != 30 || json.Unmarshal(f.Rule, &rule) != nil || !slices.Equal(rule.Symbols, symbols) {
			return c.ValidUntil
		}
		delete(want, f.ID)
	}
	return c.ValidUntil.Add(24 * time.Hour)
}

func planChecks(t *testing.T, dir, only string) checkPlan {
	t.Helper()
	var cases publicCases
	if only != "stream" {
		cases = readPublicCases(t, dir)
	}
	plan, err := selectChecks(only, cases, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if plan.only != only {
		t.Logf("daily NOT run: fixtures expired at %s, L1 unchecked", cases.ValidUntil.Format(time.RFC3339))
		if only == allSections && !plan.includes("fundamentals") {
			t.Logf("fundamentals NOT run: fixtures expired at %s, L6 unchecked", cases.fundamentalsUntil().Format(time.RFC3339))
		}
	}
	return plan
}

func selectChecks(only string, cases publicCases, now time.Time) (checkPlan, error) {
	const l2 = "Level 2 (Stream): pass"
	plan := checkPlan{only: only, validUntil: cases.ValidUntil}
	switch only {
	case allSections, legacySections:
		plan.want = []string{"Level 1 (Daily data): pass", l2}
		if !now.Before(cases.ValidUntil) {
			plan = checkPlan{only: "validation,crud,stream", want: []string{l2}}
			if until := cases.fundamentalsUntil(); only == allSections && now.Before(until) {
				plan.only = "validation,crud,fundamentals,stream"
				plan.validUntil = until
			}
		}
	case "stream":
		return checkPlan{only: only, want: []string{"  stream "}}, nil
	case "daily":
		plan.want = []string{"  daily "}
	case "fundamentals":
		plan.validUntil = cases.fundamentalsUntil()
	default:
		return checkPlan{}, errors.New("LIVE_ONLY must be daily, fundamentals, stream, " + allSections + " or " + legacySections)
	}
	if !plan.validUntil.IsZero() && !now.Before(plan.validUntil) {
		return checkPlan{}, fmt.Errorf("%s unchecked: fixtures expired at %s", only, plan.validUntil.Format(time.RFC3339))
	}
	if plan.includes("fundamentals") {
		for _, f := range cases.Fundamentals {
			if f.ID == "F03" {
				plan.f03 = f
			}
		}
	}
	return plan, nil
}

func checkRunner(t *testing.T, out string, err error, plan checkPlan, base string) {
	t.Helper()
	if plan.includes("fundamentals") {
		if failure := checkF03(t, base, plan.f03); failure != nil {
			t.Errorf("F03: %v", failure)
		} else {
			t.Log("F03 backtest confirmed HTTP 200 with an empty alerts array")
		}
	}
	if failure := plan.verify(out, err, time.Now()); failure != nil {
		t.Error(failure)
	}
}

// The runner treats missing alerts as empty. Repeat F03 under a separate user
// on the isolated engine and require the actual backtest response envelope.
func checkF03(t *testing.T, base string, f fundamentalCase) error {
	if f.ID != "F03" || len(f.Rule) == 0 || f.Days <= 0 || f.Expected == nil || len(f.Expected) != 0 {
		return errors.New("missing or invalid empty-result fixture")
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil {
		return errors.New("expected a loopback engine")
	}
	client := levelsClient{t: t, base: base, http: http.Client{
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	path := "/users/f03-" + strings.ToLower(rand.Text()) + "/rules"
	var created struct {
		RuleID string `json:"rule_id"`
	}
	if err := client.request("POST", path, string(f.Rule), http.StatusCreated, &created); err != nil {
		return err
	}
	if created.RuleID == "" {
		return errors.New("missing rule_id")
	}
	path += "/" + url.PathEscape(created.RuleID) + "/backtest?days=" + strconv.Itoa(f.Days)
	var result map[string][]json.RawMessage
	if err := client.request("GET", path, "", http.StatusOK, &result); err != nil {
		return err
	}
	if len(result) != 1 || result["alerts"] == nil || len(result["alerts"]) != 0 {
		return errors.New("expected an empty alerts array")
	}
	return nil
}

func (p checkPlan) verify(out string, err error, now time.Time) error {
	if err != nil {
		return fmt.Errorf("organizer runner failed: %w", err)
	}
	if !p.validUntil.IsZero() && !now.Before(p.validUntil) {
		return errors.New("fixtures expired during the run, results unverified")
	}
	summary := runnerSummary(out)
	for _, want := range p.want {
		if !strings.Contains(summary, want) {
			return fmt.Errorf("organizer summary missing %q", want)
		}
	}
	// The runner scores only L1-L3 and can silently omit an absent section.
	if p.includes("fundamentals") {
		if !slices.Contains(strings.Split(summary, "\n"), "  fundamentals 3/3") {
			return errors.New("organizer summary missing fundamentals 3/3")
		}
		for _, id := range []string{"F01", "F02", "F03"} {
			if !strings.Contains(out, "\n  [PASS] "+id+" ") {
				return fmt.Errorf("organizer runner did not pass %s", id)
			}
		}
	}
	return nil
}

func runnerSummary(out string) string {
	if i := strings.LastIndex(out, "\nSummary\n"); i >= 0 {
		return strings.TrimRight(out[i+len("\nSummary\n"):], "\n")
	}
	return "  (no summary)"
}

func exitStatus(err error) string {
	if err == nil {
		return "exit 0"
	}
	return err.Error()
}

func readPublicCases(t *testing.T, dir string) publicCases {
	t.Helper()
	var cases publicCases
	data, err := os.ReadFile(filepath.Join(dir, "public_cases.json"))
	if err == nil {
		err = json.Unmarshal(data, &cases)
	}
	if err != nil || cases.ValidUntil.IsZero() {
		t.Fatalf("read valid_until from public_cases.json: %v", err)
	}
	return cases
}

type streamAlert struct {
	AlertID     string         `json:"alert_id"`
	RuleID      string         `json:"rule_id"`
	Symbol      string         `json:"symbol"`
	TriggeredAt string         `json:"triggered_at"`
	DetectedAt  string         `json:"detected_at"`
	Values      map[string]any `json:"values"`
}

// checkStreamAlert requires the receipt time of a price sent after set.
func checkStreamAlert(t *testing.T, report *strings.Builder, a streamAlert, ruleID, symbol string, price float64, set time.Time) {
	t.Helper()
	triggered, err1 := time.Parse(time.RFC3339Nano, a.TriggeredAt)
	detected, err2 := time.Parse(time.RFC3339Nano, a.DetectedAt)
	switch {
	case a.AlertID == "" || a.RuleID != ruleID || a.Symbol != symbol:
		t.Fatalf("unexpected alert for rule %s on %s: %+v", ruleID, symbol, a)
	case err1 != nil || err2 != nil || !strings.HasSuffix(a.TriggeredAt, "Z") || !strings.HasSuffix(a.DetectedAt, "Z"):
		t.Fatalf("alert timestamps are not UTC RFC 3339: %+v", a)
	case triggered.Before(set.Add(-time.Millisecond)) || detected.Before(triggered):
		t.Fatalf("triggered_at %s must be the receipt of a price sent after %s and not after detected_at %s",
			a.TriggeredAt, set.UTC().Format(time.RFC3339Nano), a.DetectedAt)
	case !containsNumber(a.Values, price):
		t.Fatalf("alert values %v do not include the WebSocket price %v", a.Values, price)
	}
	fmt.Fprintf(report, "  alert %s %v: receipt %s after the price change, detected %s later\n", symbol, price,
		triggered.Sub(set).Round(time.Millisecond), detected.Sub(triggered).Round(time.Millisecond))
}

func containsNumber(v any, want float64) bool {
	switch v := v.(type) {
	case float64:
		return math.Abs(v-want) < 1e-9
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && math.Abs(f-want) < 1e-9
	case map[string]any:
		for _, item := range v {
			if containsNumber(item, want) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if containsNumber(item, want) {
				return true
			}
		}
	}
	return false
}

type levelsClient struct {
	t    *testing.T
	base string
	http http.Client
}

func (c *levelsClient) do(method, path, body string, status int, result any) {
	c.t.Helper()
	if err := c.request(method, path, body, status, result); err != nil {
		c.t.Fatal(err)
	}
}

func (c *levelsClient) request(method, path, body string, status int, result any) error {
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.base+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		return fmt.Errorf("%s %s: got %s, want %d", method, path, resp.Status, status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func (c *levelsClient) createRule(user, symbol string, threshold float64) string {
	c.t.Helper()
	var created struct {
		RuleID string `json:"rule_id"`
	}
	body := fmt.Sprintf(`{"name":"levels %s","symbols":[%q],"condition":{"left":{"price":{}},"op":"gt","right":{"value":%v}}}`,
		symbol, symbol, threshold)
	c.do("POST", "/users/"+user+"/rules", body, http.StatusCreated, &created)
	if created.RuleID == "" {
		c.t.Fatal("created rule has no rule_id")
	}
	return created.RuleID
}

func (c *levelsClient) alerts(user string) []streamAlert {
	c.t.Helper()
	var list struct {
		Alerts []streamAlert `json:"alerts"`
	}
	c.do("GET", "/users/"+user+"/alerts", "", http.StatusOK, &list)
	return list.Alerts
}

// waitAlerts returns exactly n alerts, failing on extras or at the deadline.
func (c *levelsClient) waitAlerts(user string, n int, deadline time.Time) []streamAlert {
	c.t.Helper()
	for {
		got := c.alerts(user)
		if len(got) > n {
			c.t.Fatalf("expected %d alerts, got %d: %+v", n, len(got), got)
		}
		if len(got) == n {
			return got
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("expected %d alerts by %s, got %d", n, deadline.Format(time.RFC3339), len(got))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// engineLog keeps the latest engine output for failure reports.
type engineLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *engineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len() > 4<<20 {
		l.buf.Next(l.buf.Len() - 1<<20)
	}
	return l.buf.Write(p)
}

func (l *engineLog) tail(n int) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buf.Bytes()
	return string(b[max(0, len(b)-n):])
}

type instrument struct {
	exchange, mic, country, kind, currency, base, quote, timezone string
}

func (i instrument) fields() map[string]any {
	fields := map[string]any{"exchange": i.exchange, "type": i.kind}
	if i.currency != "" {
		fields["currency"], fields["mic_code"] = i.currency, i.mic
	} else {
		fields["currency_base"], fields["currency_quote"] = i.base, i.quote
	}
	return fields
}

func (i instrument) stock() bool { return i.currency != "" }

var (
	nasdaq      = instrument{"NASDAQ", "XNGS", "United States", "Common Stock", "USD", "", "", "America/New_York"}
	instruments = map[string]instrument{
		"AAPL":    nasdaq,
		"MSFT":    nasdaq,
		"SPY":     {"NYSE", "ARCX", "United States", "ETF", "USD", "", "", "America/New_York"},
		"BTC/USD": {"Coinbase Pro", "", "", "Digital Currency", "", "Bitcoin", "US Dollar", "UTC"},
		"ETH/USD": {"Coinbase Pro", "", "", "Digital Currency", "", "Ethereum", "US Dollar", "UTC"},
		"EUR/USD": {"PHYSICAL CURRENCY", "", "", "Physical Currency", "", "Euro", "US Dollar", "UTC"},
		"GBP/USD": {"PHYSICAL CURRENCY", "", "", "Physical Currency", "", "British Pound", "US Dollar", "UTC"},
		"USD/JPY": {"PHYSICAL CURRENCY", "", "", "Physical Currency", "", "US Dollar", "Japanese Yen", "UTC"},
		"AUD/USD": {"PHYSICAL CURRENCY", "", "", "Physical Currency", "", "Australian Dollar", "US Dollar", "UTC"},
	}
	intradayIntervals = map[string]time.Duration{"1min": time.Minute, "5min": 5 * time.Minute,
		"15min": 15 * time.Minute, "30min": 30 * time.Minute, "1h": time.Hour}
	indicatorNames   = map[string]string{"sma": "SMA - Simple Moving Average", "rsi": "RSI - Relative Strength Index"}
	indicatorPeriods = map[string]string{"sma": "20", "rsi": "14"}
)

type dailyRow struct {
	Date  string  `json:"date"`
	Close float64 `json:"close"`
	RSI   float64 `json:"rsi_14"`
	SMA   float64 `json:"sma_20"`
}

type pricePoint struct {
	at    time.Time
	price float64
}

type quoteConn struct {
	id     int
	ws     *websocket.Conn
	wmu    sync.Mutex
	closed bool            // guarded by fakeMarket.mu
	active map[string]bool // guarded by fakeMarket.mu
}

func (c *quoteConn) write(v any) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.ws.WriteJSON(v)
}

type fakeEvent struct {
	conn   int
	symbol string
	price  float64
	at     time.Time
}

// fakeMarket serves /time_series, /sma, /rsi and /earnings from the fixture inputs and
// intraday candles and WebSocket prices from one controlled price timeline.
type fakeMarket struct {
	candles          map[string][]dailyRow
	earnings         map[string]json.RawMessage
	credits          map[int64]int // all REST attempts per UTC minute across restarts
	restURL, wsURL   string
	mu               sync.Mutex
	timeline         map[string][]pricePoint
	conns            []*quoteConn
	subs, sent       []fakeEvent
	served, unserved map[string]int
	faults           []string
}

func newFakeMarket(t *testing.T, evalDir string) *fakeMarket {
	t.Helper()
	var fixture struct {
		Candles  map[string][]dailyRow      `json:"candles"`
		Earnings map[string]json.RawMessage `json:"earnings"`
	}
	data, err := os.ReadFile(filepath.Join(evalDir, "public_candles.json"))
	if err == nil {
		err = json.Unmarshal(data, &fixture)
	}
	if err != nil || len(fixture.Candles) == 0 {
		t.Fatalf("read public_candles.json: %v", err)
	}
	// The provider can return positive earnings for an ETF. This synthetic
	// report would trigger F03 if the engine ignored /time_series meta.type.
	earnings := map[string]json.RawMessage{
		"SPY": json.RawMessage(`{"earnings":[{"date":"2026-11-02","time":"After Hours","eps_estimate":2,"eps_actual":2.1,"difference":0.1,"surprise_prc":5}]}`),
	}
	for _, symbol := range []string{"AAPL", "MSFT"} {
		raw := fixture.Earnings[symbol]
		var payload struct {
			Earnings []json.RawMessage `json:"earnings"`
		}
		if json.Unmarshal(raw, &payload) != nil || len(payload.Earnings) == 0 {
			t.Fatalf("missing /earnings fixture for %s", symbol)
		}
		earnings[symbol] = raw
	}
	m := &fakeMarket{candles: fixture.Candles, earnings: earnings, credits: map[int64]int{}, timeline: map[string][]pricePoint{},
		served: map[string]int{}, unserved: map[string]int{}}
	for symbol, rows := range fixture.Candles {
		m.timeline[symbol] = []pricePoint{{price: rows[len(rows)-1].Close}}
	}
	rest := httptest.NewServer(http.HandlerFunc(m.serveREST))
	t.Cleanup(rest.Close)
	quotes := httptest.NewServer(http.HandlerFunc(m.serveQuotes))
	t.Cleanup(func() {
		m.mu.Lock()
		for _, c := range m.conns {
			_ = c.ws.Close()
		}
		m.mu.Unlock()
		quotes.Close()
	})
	m.restURL, m.wsURL = rest.URL, "ws"+strings.TrimPrefix(quotes.URL, "http")+quotesPath
	for _, u := range []string{m.restURL, quotes.URL} {
		if !strings.HasPrefix(u, "http://127.0.0.1:") {
			t.Fatalf("market fake is not on loopback: %s", u)
		}
	}
	return m
}

func (m *fakeMarket) fault(format string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.faults = append(m.faults, fmt.Sprintf(format, args...))
}

// setPrice returns a time before any frame carrying the new price.
func (m *fakeMarket) setPrice(symbol string, price float64) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.timeline[symbol] = append(m.timeline[symbol], pricePoint{now, price})
	return now
}

func (m *fakeMarket) priceAtLocked(symbol string, at time.Time) float64 {
	price := 100.0
	for _, p := range m.timeline[symbol] {
		if p.at.After(at) {
			break
		}
		price = p.price
	}
	return price
}

func lookupInstrument(symbol string) instrument {
	if i, ok := instruments[symbol]; ok {
		return i
	}
	if strings.Contains(symbol, "/") {
		return instrument{"PHYSICAL CURRENCY", "", "", "Physical Currency", "", "", "", "UTC"}
	}
	return instrument{"NASDAQ", "", "United States", "Common Stock", "USD", "", "", "America/New_York"}
}

var errMissingEndpoint = errors.New("endpoint is not provided by the local fixture")

func restError(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "status": "error"})
}

func (m *fakeMarket) checkEarnings(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, symbol := range []string{"AAPL", "MSFT"} {
		if m.served["/earnings "+symbol] == 0 {
			t.Errorf("no successful /earnings request for %s", symbol)
		}
	}
	if n := m.served["/earnings SPY"]; n != 0 {
		t.Errorf("unexpected /earnings requests for ETF SPY: %d", n)
	}
	for call := range m.served {
		if strings.HasPrefix(call, "/time_series SPY 1day ") && lookupInstrument("SPY").kind == "ETF" {
			return
		}
	}
	t.Error("missing daily /time_series for SPY with ETF metadata")
}

func (m *fakeMarket) serveREST(w http.ResponseWriter, r *http.Request) {
	m.serveRESTAt(w, r, time.Now())
}

func (m *fakeMarket) serveRESTAt(w http.ResponseWriter, r *http.Request, now time.Time) {
	minute := now.Unix() / 60
	m.mu.Lock()
	m.credits[minute]++
	overBudget := m.credits[minute] > 610
	m.mu.Unlock()
	w.Header().Set("Api-Credits-Used", "1")
	if overBudget {
		m.fault("exceeded 610 REST calls in a UTC minute")
		restError(w, http.StatusTooManyRequests, "credit limit exceeded")
		return
	}
	q, queryErr := url.ParseQuery(r.URL.RawQuery)
	if queryErr != nil {
		m.fault("invalid REST query")
		restError(w, http.StatusBadRequest, "invalid query")
		return
	}
	key := q.Get("apikey")
	if key == "" {
		key = strings.TrimPrefix(r.Header.Get("Authorization"), "apikey ")
	}
	symbol := q.Get("symbol")
	call := strings.TrimSpace(fmt.Sprintf("%s %s %s", r.URL.Path, symbol, q.Get("interval")))
	if q.Get("interval") == "1day" {
		call += " outputsize=" + q.Get("outputsize") + " order=" + q.Get("order")
	}
	if key != syntheticAPIKey {
		m.mu.Lock()
		m.unserved[call+": unauthorized"]++
		m.mu.Unlock()
		m.fault("REST %s without the synthetic API key", call)
		restError(w, http.StatusUnauthorized, "**apikey** parameter is incorrect or not specified")
		return
	}
	if strings.HasPrefix(symbol, "EVAL:") {
		m.fault("REST request for an injected symbol: %s", call)
	}
	body, err := m.restResponse(r, q)
	if err != nil && r.URL.Path == "/earnings" {
		m.fault("REST %s: %v", call, err)
	}
	m.mu.Lock()
	if err != nil {
		m.unserved[call+": "+err.Error()]++
	} else {
		m.served[call]++
	}
	m.mu.Unlock()
	if errors.Is(err, errMissingEndpoint) {
		restError(w, http.StatusNotFound, err.Error())
		return
	} else if err != nil {
		restError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (m *fakeMarket) restResponse(r *http.Request, q url.Values) ([]byte, error) {
	if r.URL.Path != "/earnings" {
		values, meta, err := m.series(r.URL.Path, q)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"meta": meta, "values": values, "status": "ok"})
	}
	if r.Method != http.MethodGet || len(q["symbol"]) != 1 {
		return nil, errors.New("expected GET /earnings with one symbol")
	}
	for name, values := range q {
		if len(values) != 1 || (name != "symbol" && name != "apikey" && name != "format") {
			return nil, errors.New("unexpected /earnings query parameter")
		}
	}
	if q.Has("format") && !strings.EqualFold(q.Get("format"), "JSON") {
		return nil, errors.New("expected JSON format")
	}
	body := m.earnings[q.Get("symbol")]
	if body == nil {
		return nil, errors.New("symbol has no /earnings fixture")
	}
	return body, nil
}

func (m *fakeMarket) series(path string, q url.Values) ([]map[string]string, map[string]any, error) {
	symbol, interval := q.Get("symbol"), q.Get("interval")
	inst := lookupInstrument(symbol)
	meta := inst.fields()
	meta["symbol"], meta["interval"], meta["exchange_timezone"] = symbol, interval, inst.timezone
	line := strings.TrimPrefix(path, "/")
	switch path {
	case "/time_series":
		line = ""
	case "/sma", "/rsi":
		period := indicatorPeriods[line]
		if q.Get("time_period") != period || (q.Get("series_type") != "" && q.Get("series_type") != "close") || interval != "1day" {
			return nil, nil, fmt.Errorf("local fixture provides %s only for 1day, time_period=%s, series_type=close", line, period)
		}
		n, _ := strconv.Atoi(period)
		meta["indicator"] = map[string]any{"name": indicatorNames[line], "series_type": "close", "time_period": n}
	default:
		return nil, nil, errMissingEndpoint
	}
	var rows []map[string]string
	if d, ok := intradayIntervals[interval]; ok && line == "" {
		rows = m.intraday(symbol, d, inst)
	} else if interval != "1day" {
		return nil, nil, fmt.Errorf("**interval** %q is not supported by the local fixture", interval)
	} else if daily, ok := m.candles[symbol]; !ok {
		return nil, nil, fmt.Errorf("**symbol** not found: %s. Please specify it correctly according to API Reference", symbol)
	} else {
		rows = dailyValues(daily, line, inst)
		if line == "" && len(daily) > 0 {
			// The provider counts closed candles independently of indicator values.
			// Extend only the price response, flat at the first fixture close.
			date, err := time.Parse(time.DateOnly, daily[0].Date)
			if err != nil {
				return nil, nil, err
			}
			for len(rows) < len(daily)+syntheticCloses {
				date = date.AddDate(0, 0, -1)
				if inst.stock() && (date.Weekday() == time.Saturday || date.Weekday() == time.Sunday) {
					continue
				}
				row := maps.Clone(rows[len(daily)-1])
				row["datetime"] = date.Format(time.DateOnly)
				rows = append(rows, row)
			}
		}
	}
	rows = selectRows(rows, q)
	if len(rows) == 0 {
		return nil, nil, fmt.Errorf("no data is available on the specified dates. Try setting different start/end dates")
	}
	return rows, meta, nil
}

// dailyValues returns newest-first fixture rows. Open is the previous close.
func dailyValues(daily []dailyRow, line string, inst instrument) []map[string]string {
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	rows := make([]map[string]string, 0, len(daily))
	for i := len(daily) - 1; i >= 0; i-- {
		c := daily[i]
		row := map[string]string{"datetime": c.Date}
		switch line {
		case "sma":
			row["sma"] = num(c.SMA)
		case "rsi":
			row["rsi"] = num(c.RSI)
		default:
			open := c.Close
			if i > 0 {
				open = daily[i-1].Close
			}
			row["open"], row["high"], row["low"], row["close"] = num(open), num(max(open, c.Close)), num(min(open, c.Close)), num(c.Close)
			if inst.stock() {
				row["volume"] = "1000000"
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// intraday derives newest-first candles, including the open one, from the price timeline.
func (m *fakeMarket) intraday(symbol string, d time.Duration, inst instrument) []map[string]string {
	loc, err := time.LoadLocation(inst.timezone)
	if err != nil {
		loc = time.UTC
	}
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	rows := make([]map[string]string, 0, 500)
	for i := range 500 {
		start := now.Truncate(d).Add(-time.Duration(i) * d)
		end := start.Add(d)
		if end.After(now) {
			end = now
		}
		open, closing := m.priceAtLocked(symbol, start), m.priceAtLocked(symbol, end)
		high, low := max(open, closing), min(open, closing)
		for _, p := range m.timeline[symbol] {
			if p.at.After(start) && !p.at.After(end) {
				high, low = max(high, p.price), min(low, p.price)
			}
		}
		rows = append(rows, map[string]string{"datetime": start.In(loc).Format(time.DateTime),
			"open": num(open), "high": num(high), "low": num(low), "close": num(closing)})
	}
	return rows
}

// selectRows applies inclusive start_date/end_date, outputsize and order like the API.
func selectRows(rows []map[string]string, q url.Values) []map[string]string {
	start := strings.Replace(q.Get("start_date"), "T", " ", 1)
	end := strings.Replace(q.Get("end_date"), "T", " ", 1)
	cmp := func(a, b string) int { n := min(len(a), len(b)); return strings.Compare(a[:n], b[:n]) }
	var kept []map[string]string
	for _, row := range rows {
		if (start == "" || cmp(row["datetime"], start) >= 0) && (end == "" || cmp(row["datetime"], end) <= 0) {
			kept = append(kept, row)
		}
	}
	size := 30
	if start != "" || end != "" {
		size = 5000
	}
	if n, err := strconv.Atoi(q.Get("outputsize")); err == nil && n > 0 {
		size = min(n, 5000)
	}
	kept = kept[:min(size, len(kept))]
	if strings.EqualFold(q.Get("order"), "asc") {
		slices.Reverse(kept)
	}
	return kept
}

func (m *fakeMarket) serveQuotes(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("apikey")
	if key == "" {
		key = r.Header.Get("X-TD-APIKEY")
	}
	if r.URL.Path != quotesPath || key != syntheticAPIKey {
		m.fault("WebSocket request to %s without the synthetic API key or on another path", r.URL.Path)
		restError(w, http.StatusUnauthorized, "**apikey** parameter is incorrect or not specified")
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		m.fault("WebSocket upgrade failed: %v", err)
		return
	}
	c := &quoteConn{ws: ws, active: map[string]bool{}}
	m.mu.Lock()
	c.id = len(m.conns) + 1
	m.conns = append(m.conns, c)
	m.mu.Unlock()
	done := make(chan struct{})
	go m.stream(c, done)
	defer func() {
		close(done)
		m.mu.Lock()
		c.closed = true
		m.mu.Unlock()
		_ = ws.Close()
	}()
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var msg struct {
			Action string `json:"action"`
			Params struct {
				Symbols json.RawMessage `json:"symbols"`
			} `json:"params"`
		}
		var reply map[string]any
		switch err := json.Unmarshal(data, &msg); {
		case err != nil:
			m.fault("malformed WebSocket frame %q", data)
			continue
		case msg.Action == "subscribe" || msg.Action == "unsubscribe":
			reply = m.subscribe(c, msg.Action, parseSymbols(msg.Params.Symbols))
		case msg.Action == "reset":
			m.mu.Lock()
			clear(c.active)
			m.mu.Unlock()
			reply = map[string]any{"event": "reset-status", "status": "ok"}
		case msg.Action == "heartbeat":
			reply = map[string]any{"event": "heartbeat", "status": "ok"}
		default:
			m.fault("unknown WebSocket action %q", msg.Action)
			continue
		}
		if c.write(reply) != nil {
			return
		}
	}
}

func parseSymbols(raw json.RawMessage) []string {
	var list string
	if json.Unmarshal(raw, &list) == nil {
		var symbols []string
		for s := range strings.SplitSeq(list, ",") {
			if s = strings.TrimSpace(s); s != "" {
				symbols = append(symbols, s)
			}
		}
		return symbols
	}
	if names := []string(nil); json.Unmarshal(raw, &names) == nil {
		return names
	}
	var objects []struct {
		Symbol string `json:"symbol"`
	}
	if json.Unmarshal(raw, &objects) != nil {
		return []string{""} // reported as a fault
	}
	names := make([]string, 0, len(objects))
	for _, o := range objects {
		names = append(names, o.Symbol)
	}
	return names
}

func (m *fakeMarket) subscribe(c *quoteConn, action string, symbols []string) map[string]any {
	var success, fails []map[string]string
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, s := range symbols {
		if s == "" || strings.HasPrefix(s, "EVAL:") {
			m.faults = append(m.faults, fmt.Sprintf("WebSocket %s for %q", action, s))
			fails = append(fails, map[string]string{"symbol": s})
			continue
		}
		if action == "unsubscribe" {
			delete(c.active, s)
		} else if !c.active[s] {
			c.active[s] = true
			m.subs = append(m.subs, fakeEvent{conn: c.id, symbol: s, at: now})
		}
		i := lookupInstrument(s)
		success = append(success, map[string]string{"symbol": s, "exchange": i.exchange,
			"mic_code": i.mic, "country": i.country, "type": i.kind})
	}
	status := "ok"
	if len(fails) > 0 {
		status = "error"
	}
	return map[string]any{"event": action + "-status", "status": status, "success": success, "fails": fails}
}

// stream sends the scenario price of every subscribed symbol each tick.
func (m *fakeMarket) stream(c *quoteConn, done <-chan struct{}) {
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}
		m.mu.Lock()
		symbols := make([]string, 0, len(c.active))
		for s := range c.active {
			symbols = append(symbols, s)
		}
		m.mu.Unlock()
		slices.Sort(symbols)
		for _, s := range symbols {
			m.mu.Lock()
			at := time.Now()
			price := m.priceAtLocked(s, at)
			m.mu.Unlock()
			i := lookupInstrument(s)
			event := i.fields()
			event["event"], event["symbol"], event["timestamp"], event["price"] = "price", s, at.Unix(), price
			if i.stock() {
				event["day_volume"] = 1000000
			} else {
				event["bid"], event["ask"] = price, price
			}
			if c.write(event) != nil {
				return
			}
			m.mu.Lock()
			m.sent = append(m.sent, fakeEvent{c.id, s, price, at})
			m.mu.Unlock()
		}
	}
}

func (m *fakeMarket) activeSymbols() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var symbols []string
	for _, c := range m.conns {
		for s := range c.active {
			if !c.closed && !slices.Contains(symbols, s) {
				symbols = append(symbols, s)
			}
		}
	}
	slices.Sort(symbols)
	return symbols
}

func waitUntil(t *testing.T, timeout time.Duration, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
	}
}

// waitSubscribed returns when symbol was first subscribed at or after since.
func (m *fakeMarket) waitSubscribed(t *testing.T, symbol string, since time.Time, timeout time.Duration) time.Time {
	t.Helper()
	return since.Add(m.waitResubscribed(t, []string{symbol}, since, timeout)[symbol])
}

// waitResubscribed returns, per symbol, the delay from since to its first subscription.
func (m *fakeMarket) waitResubscribed(t *testing.T, symbols []string, since time.Time, timeout time.Duration) map[string]time.Duration {
	t.Helper()
	found := map[string]time.Duration{}
	waitUntil(t, timeout, fmt.Sprintf("WebSocket subscriptions to %v", symbols), func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, s := range m.subs {
			if _, seen := found[s.symbol]; !seen && !s.at.Before(since) && slices.Contains(symbols, s.symbol) {
				found[s.symbol] = s.at.Sub(since)
			}
		}
		return len(found) == len(symbols)
	})
	return found
}

// waitSent returns once n frames with price were written after since.
func (m *fakeMarket) waitSent(t *testing.T, symbol string, price float64, since time.Time, n int) {
	t.Helper()
	waitUntil(t, 10*time.Second, fmt.Sprintf("%d WebSocket prices %v for %s", n, price, symbol), func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		count := 0
		for _, e := range m.sent {
			if e.symbol == symbol && e.price == price && !e.at.Before(since) {
				count++
			}
		}
		return count >= n
	})
}

// report lists the fake's traffic and fails on protocol or isolation faults.
func (m *fakeMarket) report(t *testing.T, report *strings.Builder) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	list := func(title string, counts map[string]int) {
		keys := slices.Sorted(maps.Keys(counts))
		total := 0
		for _, count := range counts {
			total += count
		}
		fmt.Fprintf(report, "%s: %d\n", title, total)
		for _, k := range keys {
			fmt.Fprintf(report, "  %4d %s\n", counts[k], k)
		}
	}
	list("REST calls served", m.served)
	list("REST calls without fixture data", m.unserved)
	perSymbol := map[string]int{}
	for _, s := range m.subs {
		perSymbol[fmt.Sprintf("connection %d: %s", s.conn, s.symbol)]++
	}
	list("WebSocket subscriptions", perSymbol)
	fmt.Fprintf(report, "WebSocket price frames sent: %d over %d connections\n", len(m.sent), len(m.conns))
	for _, f := range m.faults {
		t.Errorf("market fake: %s", f)
	}
}
