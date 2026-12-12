package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

type replayStore struct {
	engine.Store
	user string
	rule engine.Rule
}

func (s *replayStore) Create(_ context.Context, user string, rule engine.Rule) (string, error) {
	s.user, s.rule = user, rule
	s.rule.ID = "r1"
	return s.rule.ID, nil
}

func (s *replayStore) Get(_ context.Context, user, id string) (engine.Rule, error) {
	if s.user != user || s.rule.ID != id {
		return engine.Rule{}, engine.ErrNotFound
	}
	return s.rule, nil
}

type publicHistory struct {
	Candles map[string][]struct {
		Date  string
		Close float64
		RSI   float64 `json:"rsi_14"`
		SMA   float64 `json:"sma_20"`
	}
}

func (h *publicHistory) History(_ context.Context, symbol string, days int, indicators map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
	rows := h.Candles[symbol]
	if len(rows) <= days {
		return nil, fmt.Errorf("missing context for %s", symbol)
	}
	var bars []engine.DailyBar
	for _, row := range rows[len(rows)-days-1:] {
		date, err := time.Parse(time.DateOnly, row.Date)
		if err != nil {
			return nil, err
		}
		bar := engine.DailyBar{Date: row.Date, ClosedAt: date.Add(24 * time.Hour), Close: row.Close, Values: make(map[string]float64)}
		for path, request := range indicators {
			if request.Name != request.Output || len(request.Params) != 1 {
				return nil, fmt.Errorf("unexpected indicator %+v", request)
			}
			switch {
			case request.Name == "rsi" && request.Params["time_period"] == json.Number("14"):
				bar.Values[path] = row.RSI
			case request.Name == "sma" && request.Params["time_period"] == json.Number("20"):
				bar.Values[path] = row.SMA
			default:
				return nil, fmt.Errorf("unknown fixture series %+v", request)
			}
		}
		bars = append(bars, bar)
	}
	return bars, nil
}

func readPublicFixture(t *testing.T, name string, dest any) {
	t.Helper()
	dir := os.Getenv("EVAL_DIR")
	if dir == "" {
		dir = "../../twelvedata/hackathon-backend/evals"
	}
	// The Makefile accepts EVAL_DIR relative to the repository root.
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("../../..", dir)
	}
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) && os.Getenv("EVAL_DIR") == "" {
		t.Skip("set EVAL_DIR to the organizer's evals directory")
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		t.Fatal(err)
	}
}

// Exercise the public JSON over HTTP through the real compiler, evaluator,
// window selection and response encoder. No provider or database is required.
func TestPublicDaily(t *testing.T) {
	type event struct{ Symbol, Date string }
	var cases struct {
		Daily []struct {
			ID       string
			Rule     json.RawMessage
			Days     int
			Expected []event
		}
	}
	var history publicHistory
	readPublicFixture(t, "public_cases.json", &cases)
	readPublicFixture(t, "public_candles.json", &history)
	if len(cases.Daily) != 13 {
		t.Fatalf("expected D01 through D13, got %d cases", len(cases.Daily))
	}

	h := New(service.NewWithDaily(new(replayStore), &history))
	for _, test := range cases.Daily {
		t.Run(test.ID, func(t *testing.T) {
			body := request(t, h, "POST", rules, string(test.Rule), 201)
			if body != `{"rule_id":"r1"}` {
				t.Fatal(body)
			}
			body = request(t, h, "GET", fmt.Sprintf("%s?days=%d", backtest, test.Days), "", 200)
			var result api.BacktestResult
			if err := json.Unmarshal([]byte(body), &result); err != nil || result.Alerts == nil {
				t.Fatalf("invalid replay envelope %s", body)
			}
			want, got := make(map[event]int), make(map[event]int)
			for _, e := range test.Expected {
				want[e]++
			}
			for _, alert := range result.Alerts {
				got[event{alert.Symbol, alert.TriggeredAt.String()}]++
				if len(alert.Values) == 0 {
					t.Fatalf("missing firing values: %s", body)
				}
			}
			if !maps.Equal(got, want) {
				t.Fatalf("got %v, want %v", got, want)
			}
		})
	}
}

func (s *replayStore) List(_ context.Context, user string) ([]engine.Rule, error) {
	if s.user != user {
		return nil, nil
	}
	return []engine.Rule{s.rule}, nil
}

func (s *replayStore) Delete(ctx context.Context, user, id string) error {
	if _, err := s.Get(ctx, user, id); err != nil {
		return err
	}
	s.user, s.rule = "", engine.Rule{}
	return nil
}

func TestHTTPIndicatorCatalogAndLegacyRule(t *testing.T) {
	const legacy = `{"left":{"price":{}},"op":"lt","right":{"indicator":{"name":"retired_method","interval":"1day"}}}`
	store := &replayStore{user: "alice", rule: engine.Rule{ID: "r1", Symbols: []string{"AAPL"}, Condition: []byte(legacy)}}
	h := New(service.New(store))
	rule := func(params string) string {
		body := strings.Replace(ruleJSON, "EVAL:A", "AAPL", 1)
		return strings.Replace(body, `"price":{}`, `"indicator":{`+params+`}`, 1)
	}
	for _, tc := range []struct{ params, key string }{
		{`"name":"retired_method","interval":"1day"`, "name"},
		{`"name":"sma","interval":"1day","sd":2`, "sd"},
		{`"name":"sma","interval":"1day","time_peroid":2`, "time_peroid"},
		{`"name":"rsi","interval":"1h","order":"asc"`, "order"},
		{`"name":"sma","interval":"1day","apikey":"TEST_ONLY"`, "apikey"},
		{`"name":"maxindex","interval":"1day","output":"maxindex"`, "output"},
	} {
		reason := request(t, h, "POST", rules, rule(tc.params), 400)
		if !strings.Contains(reason, "condition.any[0].left.indicator."+tc.key) || strings.Contains(reason, "TEST_ONLY") {
			t.Errorf("unexpected validation reason %q", reason)
		}
	}
	if body := request(t, h, "GET", rules, "", 200); !strings.Contains(body, legacy) {
		t.Fatalf("lost original stored rule: %s", body)
	}
	request(t, h, "GET", backtest, "", 503)
	request(t, h, "DELETE", rules+"/r1", "", 204)
	if body := request(t, h, "GET", rules, "", 200); body != `{"rules":[]}` {
		t.Fatal(body)
	}
	request(t, h, "POST", rules, rule(`"name":"maxindex","interval":"1day","output":"maxidx"`), 201)
}

type coldHistory struct{ t *testing.T }

func (h coldHistory) History(_ context.Context, symbol string, _ int, indicators map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
	req := indicators["condition.any[1].right"]
	if symbol != "AAPL" || len(indicators) != 1 || req.Name != "bbands" || req.Output != "middle_band" ||
		!maps.Equal(req.Params, map[string]any{"sd": json.Number("0.5")}) {
		h.t.Fatalf("unexpected daily request: %s, %+v", symbol, indicators)
	}
	return []engine.DailyBar{{Date: "2026-01-02", Close: 0}}, nil
}

func TestHTTPColdIndicatorSnapshot(t *testing.T) {
	h := New(service.NewWithDaily(new(replayStore), coldHistory{t}))
	const raw = `{"name":"cold","symbols":["AAPL"],"condition":{"any":[
		{"left":{"price":{}},"op":"gte","right":{"value":0}},
		{"left":{"value":10},"op":"lt","right":{"indicator":{"name":"bbands","interval":"1day","sd":0.5,"output":"middle_band"}}}
	]}}`
	request(t, h, "POST", rules, raw, 201)
	body := request(t, h, "GET", backtest, "", 200)
	var result api.BacktestResult
	want := map[string]any{
		"condition.any[0].left": 0.0, "condition.any[0].right": 0.0,
		"condition.any[1].left": 10.0, "condition.any[1].right": nil,
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil || len(result.Alerts) != 1 || !maps.Equal(result.Alerts[0].Values, want) {
		t.Fatalf("unexpected alert snapshot: %s, %v", body, err)
	}
}
