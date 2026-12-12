package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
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

func (s *stub) Backtest(_ context.Context, user, id string, days int) error {
	s.owner, s.id, s.days = user, id, days
	return s.err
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

func TestQueryAndErrors(t *testing.T) {
	s := new(stub)
	h := New(s)
	request(t, h, "GET", backtest, "", 503)
	if s.days != 30 || s.owner != "alice" || s.id != "r1" {
		t.Fatalf("default query: %+v", s)
	}
	request(t, h, "GET", backtest+"?days=5", "", 503)
	if s.days != 5 {
		t.Fatalf("got %d days", s.days)
	}
	for _, q := range []string{"days", "days=", "days=1&days=2", "days=0", "days=-1", "days=1.5", "days=xyz", "days=%xy"} {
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
