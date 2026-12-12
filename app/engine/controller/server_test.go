package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

const (
	rules    = "/users/alice/rules"
	alerts   = "/users/alice/alerts"
	backtest = rules + "/r1/backtest"
	ticks    = "/eval/ticks"
	ruleJSON = `{"name":"","symbols":["EVAL:A"],"condition":{"any":[{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}]}}`
	tickJSON = `{"symbol":"EVAL:A","price":0,"timestamp":"2026-12-12T12:00:00.123456789123+01:00"}`
)

type stub struct {
	owner, id, since string
	days             int
	rule             engine.Rule
	alerts           []engine.Alert
	replay           []engine.BacktestAlert
	ticks            []engine.Tick
	err              error
}

func (s *stub) Create(_ context.Context, user string, rule engine.Rule) (string, error) {
	s.owner, s.rule = user, rule
	s.rule.ID = "r1"
	return "r1", s.err
}

func (s *stub) List(ctx context.Context, user string) ([]engine.Rule, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if user == s.owner {
		return []engine.Rule{s.rule}, s.err
	}
	return nil, s.err
}

func (s *stub) Delete(_ context.Context, user, id string) error {
	s.owner, s.id = user, id
	return s.err
}

func (s *stub) Alerts(_ context.Context, user, since string) ([]engine.Alert, error) {
	s.owner, s.since = user, since
	return s.alerts, s.err
}

func (s *stub) Backtest(_ context.Context, user, id string, days int) ([]engine.BacktestAlert, error) {
	s.owner, s.id, s.days = user, id, days
	return s.replay, s.err
}

func (s *stub) Submit(_ context.Context, batch []engine.Tick) error {
	s.ticks = batch
	return s.err
}

func request(t *testing.T, handler http.Handler, method, path, body string, want int) string {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	return response(t, handler, req, want)
}

func response(t *testing.T, handler http.Handler, req *http.Request, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != want {
		t.Fatalf("%s %s: got %d %s, want %d", req.Method, req.URL, w.Code, body, want)
	}
	if want == 204 {
		if body != "" {
			t.Fatalf("unexpected 204 body %q", body)
		}
		return body
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("expected JSON response, got %q", body)
	}
	if want >= 400 {
		var problem map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || len(problem) != 1 || problem["error"] == "" {
			t.Fatalf("expected error envelope, got %s", body)
		}
		return problem["error"]
	}
	return strings.TrimSpace(body)
}

type symbolStore struct{ replayStore }

func (s *symbolStore) List(context.Context, string) ([]engine.Rule, error) {
	return []engine.Rule{s.rule}, nil
}

func TestHTTPSymbols(t *testing.T) {
	store := new(symbolStore)
	h := New(service.New(store))
	for _, bad := range []string{"AAPL,MSFT", " AAPL", "AAPL ", " EVAL:A", "EVAL:A ", "eval:A", "Eval:A", "eVaL:A", "EVAL:A"} {
		body := strings.Replace(ruleJSON, `"EVAL:A"`, fmt.Sprintf(`"EVAL:A",%q`, bad), 1)
		if reason := request(t, h, "POST", rules, body, 400); !strings.Contains(reason, "symbols[1]") {
			t.Errorf("rule %q: %s", bad, reason)
		}
		if bad == "EVAL:A" {
			continue // Only a rule's symbol list requires uniqueness.
		}
		body = batch(tick("EVAL:A", 1, 1), tick(bad, 2, 2))
		if reason := request(t, h, "POST", ticks, body, 400); !strings.Contains(reason, "ticks[1].symbol") {
			t.Errorf("tick %q: %s", bad, reason)
		}
	}
	const symbols = `["EVAL:A","EVAL:a","EVAL:A,B","Brk.B","brk.b","BTC/USD","AAPL:NASDAQ","MSFT"]`
	request(t, h, "POST", rules, strings.Replace(ruleJSON, `["EVAL:A"]`, symbols, 1), 201)
	if got := request(t, h, "GET", rules, "", 200); !strings.Contains(got, `"symbols":`+symbols) {
		t.Fatalf("changed symbols: %s", got)
	}

	// Simulate a rule saved before real symbols excluded batch separators.
	store.rule.Symbols = []string{"BTC/USD", "AAPL,MSFT"}
	if reason := request(t, h, "GET", backtest, "", 400); !strings.Contains(reason, "symbols[1]") {
		t.Errorf("stored batch symbol: %s", reason)
	}
}

func TestRuleRoundTripAndIsolation(t *testing.T) {
	s := new(stub)
	h := New(s)
	const owner = "/users/a+b%2Fc/rules"
	req := httptest.NewRequest("POST", owner, strings.NewReader(ruleJSON))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if body := response(t, h, req, 201); body != `{"rule_id":"r1"}` || s.owner != "a+b/c" {
		t.Fatalf("owner %q, response %s", s.owner, body)
	}
	var listed struct{ Rules []engineRule }
	data := request(t, h, "GET", owner, "", 200)
	if err := json.Unmarshal([]byte(data), &listed); err != nil || len(listed.Rules) != 1 || listed.Rules[0].ID != "r1" {
		t.Fatalf("rules response %s", data)
	}
	var original engineRule
	if err := json.Unmarshal([]byte(ruleJSON), &original); err != nil {
		t.Fatal(err)
	}
	original.ID = "r1"
	if !reflect.DeepEqual(listed.Rules[0], original) {
		t.Fatalf("changed definition: %s", data)
	}
	for _, other := range []string{"a+b%252Fc", "a%20b%2Fc", "a+b", "other"} {
		if got := request(t, h, "GET", "/users/"+other+"/rules", "", 200); got != `{"rules":[]}` {
			t.Fatalf("rules leaked to %s: %s", other, got)
		}
	}
	request(t, h, "DELETE", owner+"/r1", "", 204)
	if s.owner != "a+b/c" || s.id != "r1" {
		t.Fatalf("wrong delete target: %q, %q", s.owner, s.id)
	}
}

type engineRule struct {
	ID        string   `json:"rule_id"`
	Name      string   `json:"name"`
	Symbols   []string `json:"symbols"`
	Condition any      `json:"condition"`
}

func TestTicksAndAlertTimes(t *testing.T) {
	s := new(stub)
	h := New(s)
	if got := request(t, h, "POST", ticks, `{"ticks":[]}`, 200); got != `{"accepted":0}` {
		t.Fatal(got)
	}
	if got := request(t, h, "GET", alerts, "", 200); got != `{"alerts":[]}` || s.since != "" {
		t.Fatal(got)
	}
	const instant = "2026-12-12T12:00:00.123456789123+01:00"
	body := request(t, h, "POST", ticks, `{"ticks":[`+tickJSON+`]}`, 200)
	if body != `{"accepted":1}` || len(s.ticks) != 1 || s.ticks[0] != (engine.Tick{Symbol: "EVAL:A", Timestamp: instant}) {
		t.Fatalf("got %s, ticks %+v", body, s.ticks)
	}
	s.alerts = []engine.Alert{{
		ID: "a1", RuleID: "r1", Symbol: "EVAL:A", TriggeredAt: "2026-12-12T11:00:00.123456789123Z",
		DetectedAt: time.Date(2026, 12, 12, 12, 0, 1, 123400000, time.FixedZone("CET", 3600)),
		Values:     map[string]any{"condition.left": 101.0, "condition.right": 100.0},
	}}
	body = request(t, h, "GET", alerts+"?since=2026-12-12T12:00:00.123456789123%2B01:00", "", 200)
	var result api.AlertList
	if err := json.Unmarshal([]byte(body), &result); err != nil || len(result.Alerts) != 1 || s.owner != "alice" || s.since != instant {
		t.Fatalf("since %q, alert response %s", s.since, body)
	}
	a := result.Alerts[0]
	if a.TriggeredAt != s.alerts[0].TriggeredAt || a.DetectedAt != "2026-12-12T11:00:01.123400Z" || a.Values["condition.left"] != 101.0 {
		t.Fatalf("alert response %s", body)
	}
}

func TestInvalidJSONBeforeBinding(t *testing.T) {
	h := New(nil) // Invoking any service method would produce a 500.
	for _, tc := range []struct{ path, body, part string }{
		{rules, `{"name":`, "name"},
		{rules, `[]`, "body"},
		{rules, ruleJSON + `{}`, "single"},
		{rules, `{"Name":"","symbols":[],"condition":{}}`, "Name"},
		{rules, `{"symbols":[],"condition":{}}`, "name"},
		{rules, `{"name":null,"symbols":[],"condition":{}}`, "name"},
		{rules, `{"name":"","symbols":[null],"condition":{}}`, "symbols[0]"},
		{rules, `{"name":"","symbols":[],"condition":null}`, "condition"},
		{rules, `{"name":"","symbols":[],"condition":{},"id":"x"}`, "id"},
		{rules, strings.Replace(ruleJSON, `"value":100`, `"value":0,"\u0076alue":100`, 1), "condition.any[0].right.value"},
		{rules, strings.Replace(ruleJSON, `"value":100`, `"value":1e9999`, 1), "condition.any[0].right.value"},
		{ticks, `{}`, "ticks"},
		{ticks, `{"ticks":null}`, "ticks"},
		{ticks, `{"ticks":[null]}`, "ticks[0]"},
		{ticks, `{"ticks":[],"ticks":[]}`, "duplicate"},
		{ticks, `{"ticks":[],"other":true}`, "other"},
		{ticks, `{"ticks":[` + tickJSON + `,{"symbol":"EVAL:B","timestamp":"T"}]}`, "ticks[1].price"},
		{ticks, `{"ticks":[{"symbol":null}]}`, "ticks[0].symbol"},
		{ticks, `{"ticks":[{"Price":1}]}`, "ticks[0].Price"},
		{ticks, `{"ticks":[{"price":null}]}`, "ticks[0].price"},
		{ticks, `{"ticks":[{"price":"0"}]}`, "ticks[0].price"},
		{ticks, `{"ticks":[{"price":1e-9999}]}`, "ticks[0].price"},
		{ticks, `{"ticks":[{"price":1,"price":2}]}`, "duplicate"},
		{ticks, `{"ticks":[{"price":0,"symbol":"EVAL:A"}]}`, "ticks[0].timestamp"},
	} {
		if got := request(t, h, "POST", tc.path, tc.body, 400); !strings.Contains(got, tc.part) {
			t.Errorf("body %s: expected %q in %q", tc.body, tc.part, got)
		}
	}
	for _, media := range []string{"", "text/plain", "application/jsonp"} {
		req := httptest.NewRequest("POST", ticks, strings.NewReader(`{"ticks":[]}`))
		req.Header.Set("Content-Type", media)
		response(t, h, req, 415)
	}
	request(t, h, "POST", ticks, strings.Repeat(" ", maxBodyBytes+1), 413)
}

func TestQueryParametersAreOperationSpecific(t *testing.T) {
	s := new(stub)
	h := New(s)
	for _, tc := range []struct{ method, path, body, want string }{
		{"GET", alerts + "?sinc=private", "", "only since"},
		{"GET", alerts + "?days=1", "", "only since"},
		{"GET", alerts + "?since=2026-01-01T00:00:00Z&extra=private", "", "only since"},
		{"GET", backtest + "?dayz=1", "", "only days"},
		{"GET", backtest + "?since=private", "", "only days"},
		{"GET", backtest + "?days=5&Days=private", "", "only days"},
		{"GET", rules + "?days=1", "", "no query parameters"},
		{"POST", rules + "?since=private", ruleJSON, "no query parameters"},
		{"DELETE", rules + "/r1?extra=private", "", "no query parameters"},
		{"POST", ticks + "?extra=private", batch(tickJSON), "no query parameters"},
	} {
		reason := request(t, h, tc.method, tc.path, tc.body, 400)
		if !strings.Contains(reason, tc.want) || strings.Contains(reason, "private") {
			t.Errorf("%s %s: %s", tc.method, tc.path, reason)
		}
	}
	if s.owner != "" || s.days != 0 || s.ticks != nil {
		t.Fatal("invalid query reached the service")
	}
}

func TestBacktestDaysRange(t *testing.T) {
	s := new(stub)
	h := New(s)
	for _, days := range []string{"0", "-1", "4997", "5000"} {
		reason := request(t, h, "GET", backtest+"?days="+days, "", 400)
		if !strings.Contains(reason, "days") || !strings.Contains(reason, "1 and 4996") {
			t.Errorf("days=%s: %s", days, reason)
		}
	}
	if s.owner != "" {
		t.Fatal("invalid days reached the service")
	}
	request(t, h, "GET", backtest+"?days=4996", "", 200)
	if s.days != 4996 {
		t.Fatalf("got %d days", s.days)
	}
}

func TestQueryAndErrors(t *testing.T) {
	s := new(stub)
	h := New(s)
	s.err = engine.ErrUnavailable
	request(t, h, "GET", backtest, "", 503)
	if s.days != 30 || s.owner != "alice" || s.id != "r1" {
		t.Fatalf("default query: %+v", s)
	}
	request(t, h, "GET", backtest+"?days=5", "", 503)
	if s.days != 5 {
		t.Fatalf("got %d days", s.days)
	}
	s.err = nil
	if body := request(t, h, "GET", backtest, "", 200); body != `{"alerts":[]}` {
		t.Fatal(body)
	}
	s.replay = []engine.BacktestAlert{{Symbol: "MSFT", Date: "2026-12-11", Values: map[string]any{"condition.left": 460}}}
	if body := request(t, h, "GET", backtest, "", 200); body != `{"alerts":[{"symbol":"MSFT","triggered_at":"2026-12-11","values":{"condition.left":460}}]}` {
		t.Fatal(body)
	}
	for _, q := range []string{"days", "days=", "days=1&days=2", "days=1.5", "days=xyz", "days=%xy"} {
		request(t, h, "GET", backtest+"?"+q, "", 400)
	}
	for _, q := range []string{"since", "since=", "since=%20", "since=x&since=y"} {
		request(t, h, "GET", alerts+"?"+q, "", 400)
	}
	s.err = engine.ErrNotFound
	request(t, h, "DELETE", rules+"/r1", "", 404)
	request(t, h, "GET", backtest, "", 404)
	s.err = fmt.Errorf("%w: since: invalid timestamp", engine.ErrInvalid)
	if got := request(t, h, "GET", alerts+"?since=bad", "", 400); !strings.Contains(got, "since") {
		t.Fatal(got)
	}
	s.err = errors.New("private storage details")
	if got := request(t, h, "GET", rules, "", 503); strings.Contains(got, "private") {
		t.Fatal(got)
	}
	s.err = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", rules, nil)
	response(t, h, req, 503)
}

func TestStrictJSONAndSafeErrors(t *testing.T) {
	h := New(nil)
	const secret = "synthetic-only"
	for _, tc := range []struct{ path, body, field string }{
		{rules, strings.Replace(ruleJSON, `"name":""`, `"name":"\uD800"`, 1), "name"},
		{rules, strings.Replace(ruleJSON, `"name":""`, "\"name\":\"\xff\"", 1), "name"},
		{rules, strings.Replace(ruleJSON, `"name":""`, `"name":"test\u0000"`, 1), "name"},
		{rules, strings.Replace(ruleJSON, `"value":100`, `"value":-1E-999`, 1), "condition.any[0].right.value"},
		{rules, strings.Replace(ruleJSON, `"price":{}`, `"indicator":{"name":"rsi","interval":"1day","extra":{"foo":2,"f\u006fo":1}}`, 1), "condition.any[0].left.indicator.extra.foo"},
		{rules, strings.Replace(ruleJSON, `"price":{}`, `"indicator":{"name":"rsi","interval":"1day","extra":1e999}`, 1), "condition.any[0].left.indicator.extra"},
		{rules, strings.Replace(ruleJSON, `"name":""`, `"name":{"apikey":"synthetic-only"}`, 1), "name"},
		{rules, strings.Replace(ruleJSON, `"EVAL:A"`, `"EVAL:  "`, 1), "symbols[0]"},
		{ticks, batch(tickJSON, strings.Replace(tickJSON, `"price":0`, `"price":0,"pr\u0069ce":11`, 1)), "ticks[1].price"},
		{ticks, batch(tickJSON, strings.Replace(tickJSON, `"price":0`, `"api_key":"synthetic-only"`, 1)), "ticks[1].api_key"},
		{ticks, batch(tickJSON, strings.Replace(tickJSON, `"price":0`, `"price":"synthetic-only"`, 1)), "ticks[1].price"},
	} {
		reason := request(t, h, "POST", tc.path, tc.body, 400)
		if !strings.Contains(reason, tc.field) || strings.Contains(reason, secret) || strings.Contains(reason, "Schema:") {
			t.Errorf("expected a safe error at %s, got %q", tc.field, reason)
		}
	}
	req := httptest.NewRequest("POST", ticks, strings.NewReader(batch()))
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Content-Type", "text/plain")
	response(t, h, req, 415)
}

func TestOriginalRuleBytesAndNumberRange(t *testing.T) {
	svc := new(stub)
	h := New(svc)
	const condition = `{"left": {"price":{}}, "op":"gt", "right":{"value":9007199254740993.000}}`
	request(t, h, "POST", rules, `{"name":"","symbols":["EVAL:α/β","AAPL"],"condition":`+condition+`}`, 201)
	if string(svc.rule.Condition) != condition || !reflect.DeepEqual(svc.rule.Symbols, []string{"EVAL:α/β", "AAPL"}) {
		t.Fatalf("changed rule: symbols=%v condition=%s", svc.rule.Symbols, svc.rule.Condition)
	}
	prices := batch(strings.Replace(tickJSON, `"price":0`, `"price":0E-999`, 1), strings.Replace(tickJSON, `"price":0`, `"price":5e-324`, 1))
	request(t, h, "POST", ticks, prices, 200)
	if svc.ticks[0].Price != 0 || svc.ticks[1].Price != math.SmallestNonzeroFloat64 {
		t.Fatalf("changed prices: %v", svc.ticks)
	}
}

func TestRuleDepthLeavesRoomForListResponse(t *testing.T) {
	checkRuleDepthRoundTrip(t, New(new(stub)))
}

func checkRuleDepthRoundTrip(t *testing.T, h http.Handler) {
	t.Helper()
	// Each group adds an object and an array. With the rule, comparison,
	// left operand and price object, 4,997 groups use 9,998 containers.
	rule := func(groups int, leaf string) string {
		return `{"name":"deep","symbols":["AAPL"],"condition":` +
			strings.Repeat(`{"all":[`, groups) + leaf + strings.Repeat(`]}`, groups) + `}`
	}
	const price = `{"left":{"price":{}},"op":"gt","right":{"value":1}}`
	const field = `{"left":{"field":"statistics.value"},"op":"gt","right":{"value":1}}`
	accepted := rule(4997, price)
	request(t, h, "POST", rules, accepted, 201)
	before := request(t, h, "GET", rules, "", 200)
	if !strings.Contains(before, price) {
		t.Fatal("missing comparison in deepest listable rule")
	}
	// The field operand uses one fewer container than price. Check 9,999
	// and 10,000 levels separately to catch off-by-one errors.
	for _, leaf := range []string{field, price} {
		reason := request(t, h, "POST", rules, rule(4998, leaf), 400)
		if !strings.Contains(reason, "condition") || !strings.Contains(reason, "9998") {
			t.Fatalf("unhelpful depth error: %s", reason)
		}
	}
	if after := request(t, h, "GET", rules, "", 200); after != before {
		t.Fatal("a rejected rule changed the list")
	}
}

func TestSymbolErrorsNameTheExpectedInput(t *testing.T) {
	h := New(nil)
	for _, tc := range []struct{ path, body, field, hint string }{
		{ticks, batch(tick("AAPL", 1, 1)), "ticks[0].symbol", "EVAL:"},
		{ticks, batch(tick("EVAL: ", 1, 1)), "ticks[0].symbol", "EVAL:"},
		{rules, strings.Replace(ruleJSON, "EVAL:A", "  ", 1), "symbols[0]", "nonblank symbol"},
		{rules, strings.Replace(ruleJSON, "EVAL:A", "EVAL: ", 1), "symbols[0]", "after EVAL:"},
	} {
		reason := request(t, h, "POST", tc.path, tc.body, 400)
		if !strings.Contains(reason, tc.field) || !strings.Contains(reason, tc.hint) || strings.Contains(reason, `\S`) {
			t.Errorf("expected %s and %s without a schema pattern, got %q", tc.field, tc.hint, reason)
		}
	}
}

// Ticks don't need the extra list envelope. At 10,000 levels the schema
// must still report the bad field rather than the rule depth limit.
func TestTickJSONDepth(t *testing.T) {
	nested := strings.Repeat(`[`, 9997) + `0` + strings.Repeat(`]`, 9997)
	body := batch(`{"extra":` + nested + `}`)
	if reason := request(t, New(nil), "POST", ticks, body, 400); !strings.Contains(reason, "ticks[0].extra") {
		t.Errorf("wrong tick error at decoder limit: %s", reason)
	}
}

func TestNonStringSymbolErrors(t *testing.T) {
	h := New(nil)
	for _, symbol := range []string{"42", "{}"} {
		body := strings.Replace(ruleJSON, `"EVAL:A"`, symbol, 1)
		reason := request(t, h, "POST", rules, body, 400)
		if !strings.Contains(reason, "symbols[0]") || !strings.Contains(reason, "string") || strings.Contains(reason, "EVAL:") {
			t.Errorf("expected a string type error for %s, got %q", symbol, reason)
		}
	}
}

// The exponent cancels exactly 100,000 fractional places.
func longDecimal(zeros int) string {
	return "0." + strings.Repeat("0", zeros) + "1e100000"
}

func TestLongTickPrices(t *testing.T) {
	svc := new(stub)
	h := New(svc)
	price := func(n string) string { return strings.Replace(tickJSON, `"price":0`, `"price": `+n+" ", 1) }
	one := longDecimal(99_999)
	request(t, h, "POST", ticks, batch(price(one), tickJSON, price("-"+one)), 200)
	if len(svc.ticks) != 3 || svc.ticks[0].Price != 1 || svc.ticks[1].Price != 0 || svc.ticks[2].Price != -1 {
		t.Errorf("wrong decoded prices: %+v", svc.ticks)
	}
	reason := request(t, h, "POST", ticks, batch(price(one), price(longDecimal(9_999))), 400)
	if !strings.Contains(reason, "ticks[1].price") {
		t.Errorf("missing overflow path: %s", reason)
	}
}
