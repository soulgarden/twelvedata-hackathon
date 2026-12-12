package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

func testEngine(t *testing.T) func() http.Handler {
	t.Helper()
	pool := repotest.NewPool(t)
	return func() http.Handler {
		t.Helper()
		store := repository.New(pool)
		if err := store.Migrate(t.Context()); err != nil {
			t.Fatal("migrate isolated test schema:", err)
		}
		return New(service.New(store))
	}
}

func createRule(t *testing.T, h http.Handler, op string) string {
	t.Helper()
	data := request(t, h, "POST", rules, strings.Replace(ruleJSON, "crosses_above", op, 1), 201)
	var created api.RuleCreated
	if err := json.Unmarshal([]byte(data), &created); err != nil || created.RuleId == "" {
		t.Fatalf("invalid create response: %s", data)
	}
	return created.RuleId
}

func readAlerts(t *testing.T, h http.Handler, query string, count int) []api.Alert {
	t.Helper()
	data := request(t, h, "GET", alerts+query, "", 200)
	var result api.AlertList
	if err := json.Unmarshal([]byte(data), &result); err != nil || result.Alerts == nil || len(result.Alerts) != count {
		t.Fatalf("want %d alerts, got %s", count, data)
	}
	return result.Alerts
}

func batch(items ...string) string {
	return `{"ticks":[` + strings.Join(items, ",") + `]}`
}

func tick(symbol string, price, ns int) string {
	return fmt.Sprintf(`{"symbol":%q,"price":%d,"timestamp":"2020-06-05T13:00:00.%09d+01:00"}`, symbol, price, ns)
}

// VAL-13. Send the original JSON bytes so duplicate member names survive
// until the HTTP decoder sees them, including equivalent escape sequences.
func TestHTTPRejectsInvalidRuleKeys(t *testing.T) {
	h := testEngine(t)()
	indicator := func(extra string) string {
		return strings.Replace(ruleJSON, `"price":{}`, `"indicator":{"name":"rsi","interval":"5min","time_period":14,`+extra+`}`, 1)
	}
	for _, tc := range []struct{ name, raw, path string }{
		{"Name", strings.Replace(ruleJSON, `"name"`, `"Name"`, 1), "Name"},
		{"OP", strings.Replace(ruleJSON, `"op"`, `"OP"`, 1), "condition.any[0].OP"},
		{"Left", strings.Replace(ruleJSON, `"left"`, `"Left"`, 1), "condition.any[0].Left"},
		{"Value", strings.Replace(ruleJSON, `"value"`, `"Value"`, 1), "condition.any[0].right.Value"},
		{"name and Name", strings.Replace(ruleJSON, `"name":""`, `"name":"","Name":"alias"`, 1), "Name"},
		{"duplicate parameter", indicator(`"time_period":14`), "condition.any[0].left.indicator.time_period"},
		{"escaped duplicate", indicator(`"time_\u0070eriod":15`), "condition.any[0].left.indicator.time_period"},
		{"reserved parameter", indicator(`"apikey":"synthetic-only"`), "condition.any[0].left.indicator.apikey"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reason := request(t, h, "POST", rules, tc.raw, 400)
			if !strings.Contains(reason, tc.path) || strings.Contains(reason, "synthetic-only") {
				t.Errorf("expected safe reason identifying %s, got %q", tc.path, reason)
			}
			if got := request(t, h, "GET", rules, "", 200); got != `{"rules":[]}` {
				t.Fatalf("rejected rule became visible: %s", got)
			}
		})
	}
}

// OWN-03, INJ-06 and INJ-10. Recreate all application components on the
// existing schema to exercise recovery independently of the SIGKILL check.
func TestHTTPActivationAndRecovery(t *testing.T) {
	start := testEngine(t)
	h := start()
	submit := func(price, ns, code int) {
		t.Helper()
		request(t, h, "POST", ticks, batch(tick("EVAL:A", price, ns)), code)
	}
	submit(99, 1, 200)
	// Before activation, even the first tick of a failed batch must
	// leave the committed predecessor and timestamp intact.
	rejected := batch(tick("EVAL:A", 101, 3), tick("EVAL:A", 98, 1))
	if reason := request(t, h, "POST", ticks, rejected, 400); !strings.Contains(reason, "ticks[1]") {
		t.Fatalf("missing regression index: %s", reason)
	}
	threshold := createRule(t, h, "gt")
	crossing := createRule(t, h, "crosses_above")
	readAlerts(t, h, "", 0)
	submit(101, 0, 400)
	submit(101, 2, 200)
	first := readAlerts(t, h, "", 2)
	owners := map[string]bool{}
	for _, a := range first {
		owners[a.RuleId] = true
		if a.TriggeredAt != "2020-06-05T12:00:00.000000002Z" || a.Values["condition.any[0].left"] != 101.0 || a.Values["condition.any[0].right"] != 100.0 {
			t.Fatalf("bad event snapshot: %+v", a)
		}
	}
	if !owners[threshold] || !owners[crossing] {
		t.Fatalf("wrong rules: %+v", first)
	}
	readAlerts(t, h, "?since="+url.QueryEscape(first[0].DetectedAt), 2)
	request(t, h, "GET", alerts+"?since=bad", "", 400)
	if got := request(t, h, "GET", "/users/bob/alerts", "", 200); got != `{"alerts":[]}` {
		t.Fatal(got)
	}
	request(t, h, "DELETE", "/users/bob/rules/"+crossing, "", 404)
	request(t, h, "GET", rules+"/"+crossing+"/backtest", "", 400)
	for _, id := range []string{threshold, crossing} {
		request(t, h, "DELETE", rules+"/"+id, "", 204)
		request(t, h, "DELETE", rules+"/"+id, "", 404)
		request(t, h, "GET", rules+"/"+id+"/backtest", "", 404)
	}

	submit(99, 3, 200)
	h = start()
	id := createRule(t, h, "crosses_above")
	submit(101, 2, 400)
	submit(101, 4, 200)
	got := readAlerts(t, h, "", 3)
	if got[0].AlertId != first[0].AlertId || got[1].AlertId != first[1].AlertId || got[2].RuleId != id || got[2].TriggeredAt != "2020-06-05T12:00:00.000000004Z" {
		t.Fatalf("recovered events: %+v", got)
	}
}

// INJ-07, INJ-09 and REC-07. A retry is a new request, even with no
// timestamp change. A late bad tick must roll back all symbol updates.
func TestHTTPBatchAtomicityAndRetries(t *testing.T) {
	start := testEngine(t)
	h := start()
	createRule(t, h, "gt")
	invalid := func(body string) {
		t.Helper()
		if got := request(t, h, "POST", ticks, body, 400); !strings.Contains(got, "ticks[1]") {
			t.Fatalf("missing tick index: %s", got)
		}
	}
	for _, symbol := range []string{"EVAL:", "AAPL"} {
		invalid(batch(tick("EVAL:A", 101, 10), tick(symbol, 0, 10)))
	}
	request(t, h, "POST", ticks, batch(tick("EVAL:B", 99, 5)), 200)
	invalid(batch(tick("EVAL:A", 101, 10), tick("EVAL:B", 1, 4)))
	readAlerts(t, h, "", 0)
	retry := batch(tick("EVAL:A", 99, 1), tick("EVAL:A", 101, 2))
	request(t, h, "POST", ticks, retry, 200)
	request(t, h, "POST", ticks, retry, 400)
	readAlerts(t, h, "", 1)
	request(t, h, "POST", ticks, batch(tick("EVAL:A", 99, 3)), 200)

	equal := batch(tick("EVAL:A", 101, 4), tick("EVAL:A", 99, 4), tick("EVAL:A", 102, 4))
	if got := request(t, h, "POST", ticks, equal, 200); got != `{"accepted":3}` {
		t.Fatal(got)
	}
	h = start()
	request(t, h, "POST", ticks, equal, 200)
	result := readAlerts(t, h, "", 4)
	seen := map[string]bool{}
	for i, price := range []float64{101, 101, 102, 102} {
		a := result[i]
		if a.AlertId == "" || seen[a.AlertId] || a.Values["condition.any[0].left"] != price {
			t.Fatalf("wrong retry result: %+v", result)
		}
		seen[a.AlertId] = true
	}
	future := strings.ReplaceAll(batch(tick("EVAL:A", 0, 5), tick("EVAL:A", -1, 5)), "2020-", "2099-")
	if got := request(t, h, "POST", ticks, future, 200); got != `{"accepted":2}` {
		t.Fatal(got)
	}
}

// OP-11. A valid deep union binds once, and one bad leaf reports its full path.
func TestNestedConditionValidation(t *testing.T) {
	h := testEngine(t)()
	condition := `{"left":{"price":{}},"op":"gt","right":{"value":100}}`
	path := ".right.Value"
	for i := range 24 {
		group := []string{"all", "any"}[i%2]
		condition = fmt.Sprintf(`{"%s":[%s]}`, group, condition)
		path = "." + group + "[0]" + path
	}
	rule := `{"name":"deep","symbols":["EVAL:A"],"condition":` + condition + `}`
	request(t, h, "POST", rules, rule, 201)
	bad := strings.Replace(rule, `"value"`, `"Value"`, 1)
	if got := request(t, h, "POST", rules, bad, 400); !strings.Contains(got, "condition"+path) {
		t.Fatalf("missing deep operand path: %s", got)
	}
}

func TestHTTPStoredRuleDepthRoundTrip(t *testing.T) {
	checkRuleDepthRoundTrip(t, testEngine(t)())
}

func TestHTTPLongIndicatorPeriod(t *testing.T) {
	h := testEngine(t)()
	rule := func(period string) string {
		return `{"name":"long","symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"sma","interval":"1day","time_period":` + period + `}},"op":"gt","right":{"value":1}}}`
	}
	for _, invalid := range []string{longDecimal(9_999), "3." + strings.Repeat("0", 10_000) + "1"} {
		if reason := request(t, h, "POST", rules, rule(invalid), 400); !strings.Contains(reason, "condition.left.indicator.time_period") {
			t.Errorf("missing invalid period path: %s", reason)
		}
	}
	one := longDecimal(99_999)
	request(t, h, "POST", rules, rule(one), 201)
	if listed := request(t, h, "GET", rules, "", 200); !strings.Contains(listed, `"time_period":`+one) {
		t.Fatal("original period missing from listed rule")
	}
}
