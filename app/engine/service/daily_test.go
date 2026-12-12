package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

type historyFunc func(context.Context, string, int, map[string]engine.IndicatorRequest) ([]engine.DailyBar, error)

func (f historyFunc) History(ctx context.Context, symbol string, days int, indicators map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
	return f(ctx, symbol, days, indicators)
}

func sessions(prices ...float64) []engine.DailyBar {
	bars := make([]engine.DailyBar, len(prices))
	for i, price := range prices {
		date := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC)
		bars[i] = engine.DailyBar{Date: date.Format(time.DateOnly), ClosedAt: date.Add(24 * time.Hour), Close: price}
	}
	return bars
}

func replayRule(raw string, symbols ...string) *ruleStore {
	return &ruleStore{user: "u", rule: engine.Rule{ID: "r", Symbols: symbols, Condition: []byte(raw)}}
}

func TestDailyIndicatorRequests(t *testing.T) {
	for _, test := range []struct{ params, output string }{
		{`"name":"macd"`, "macd"},
		{`"name":"bbands"`, "upper_band"},
		{`"name":"bbands","output":"lower_band"`, "lower_band"},
		{`"name":"stoch"`, "slow_k"},
		{`"name":"maxindex"`, "maxidx"},
		{`"name":"rsi","output":"rsi"`, "rsi"},
		{`"name":"vwap"`, "vwap"},
		{`"name":"vwap","sd":2,"sd_time_period":12`, "vwap_lower"},
		{`"name":"minindex","output":"minidx"`, "minidx"},
	} {
		c, err := compile([]byte(indicator(test.params + `,"interval":"1day"`)))
		if err != nil {
			t.Fatal(err)
		}
		if result := c.indicators["condition.right"].Output; result != test.output {
			t.Errorf("%s: selected %q, want %q", test.params, result, test.output)
		}
	}
}

func TestDailyCrossingBothLinesAndMissingPair(t *testing.T) {
	const raw = `{"all":[{"any":[{"left":{"indicator":{"name":"macd","interval":"1day","fast_period":7}},
	    "op":"crosses_above","right":{"indicator":{"name":"macd","interval":"1day","fast_period":7,"output":"macd_signal"}}}]}]}`
	const left, right = "condition.all[0].any[0].left", "condition.all[0].any[0].right"
	params := map[string]any{"fast_period": json.Number("7")}
	want := map[string]engine.IndicatorRequest{
		left:  {Name: "macd", Output: "macd", Params: params},
		right: {Name: "macd", Output: "macd_signal", Params: params},
	}
	bars := sessions(1, 2, 3, 4, 5, 6, 7)
	bars[0].Values = map[string]float64{left: 100, right: 100} // Pre-window equality.
	bars[1].Values = map[string]float64{left: 99, right: 98}   // Both sides fell.
	bars[2].Values = map[string]float64{left: 10, right: 11}
	bars[3].Values = map[string]float64{right: 12} // Missing left breaks adjacency.
	bars[4].Values = map[string]float64{left: 13, right: 12}
	bars[5].Values = map[string]float64{left: 0, right: 1}
	bars[6].Values = map[string]float64{left: 0, right: -1}
	s := NewWithDaily(replayRule(raw, "SYM"), historyFunc(func(_ context.Context, symbol string, days int, got map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		if symbol != "SYM" || days != 6 || !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected request %s %d %+v", symbol, days, got)
		}
		return bars, nil
	}))
	alerts, err := s.Backtest(t.Context(), "u", "r", 6)
	expected := []engine.BacktestAlert{
		{Symbol: "SYM", Date: bars[1].Date, Values: map[string]any{left: 99.0, right: 98.0}},
		{Symbol: "SYM", Date: bars[6].Date, Values: map[string]any{left: 0.0, right: -1.0}},
	}
	if err != nil || !reflect.DeepEqual(alerts, expected) {
		t.Fatalf("got %+v, %v", alerts, err)
	}
}

func TestDailyReplayArmedAndIsolated(t *testing.T) {
	raw := `{"any":[` + threshold + `,` + daily + `]}`
	store := replayRule(raw, "A", "B")
	bars := sessions(101, 102, 99, 99, 101)
	for i, rsi := range []float64{0, 30, 30} {
		bars[i+2].Values = map[string]float64{"condition.any[1].left": rsi}
	}
	s := NewWithDaily(store, historyFunc(func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		if symbol == "B" {
			return bars[4:], nil // Confirmed short history.
		}
		return bars, nil
	}))
	for range 2 {
		alerts, err := s.Backtest(t.Context(), "u", "r", 4)
		if err != nil || len(alerts) != 3 || alerts[0].Date != bars[1].Date || alerts[1].Date != bars[4].Date || alerts[2].Symbol != "B" {
			t.Fatalf("unexpected firings %+v, err %v", alerts, err)
		}
		// The cold RSI cannot become a zero. The price branch can still fire.
		want := map[string]any{"condition.any[0].left": 102.0, "condition.any[0].right": 100.0, "condition.any[1].left": nil, "condition.any[1].right": 30.0}
		if !maps.Equal(alerts[0].Values, want) {
			t.Fatal(alerts[0].Values)
		}
	}
}

func TestDailyReplayFailuresAreAtomic(t *testing.T) {
	bad := sessions(102, 103)
	bad[1].Date = bad[0].Date
	for _, invalid := range [][]engine.DailyBar{nil, bad, sessions(math.Inf(1)), sessions(math.NaN())} {
		store := replayRule(`{"any":[`+threshold+`,`+daily+`]}`, "A", "B")
		s := NewWithDaily(store, historyFunc(func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
			if symbol == "A" {
				return sessions(101), nil
			}
			if invalid == nil {
				return sessions(102), errors.New("private provider details")
			}
			return invalid, nil
		}))
		if alerts, err := s.Backtest(t.Context(), "u", "r", 30); alerts != nil || err != engine.ErrUnavailable {
			t.Fatalf("partial results or leaked error: %v, %v", alerts, err)
		}
	}
	store := replayRule(`{"any":[`+threshold+`,`+field+`]}`, "A")
	s := NewWithDaily(store, historyFunc(func(context.Context, string, int, map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		t.Fatal("unexpected fetch for unsupported fields")
		return nil, nil
	}))
	if _, err := s.Backtest(t.Context(), "u", "r", 1); !errors.Is(err, engine.ErrUnavailable) {
		t.Fatal(err)
	}
}

type scheduledStore struct {
	engine.Store
	rules []engine.ScheduledRule
	saved map[string][]engine.DailyCheck
}

func (s *scheduledStore) ActiveRules(context.Context) ([]engine.ScheduledRule, error) {
	return s.rules, nil
}

func (s *scheduledStore) SaveDaily(_ context.Context, id, symbol string, checks []engine.DailyCheck) error {
	s.saved[id+symbol] = append(s.saved[id+symbol], checks...)
	return nil
}

func TestDailyChecksBoundaries(t *testing.T) {
	c, err := compile([]byte(crossing))
	if err != nil {
		t.Fatal(err)
	}
	bars := sessions(99, 100, 101, 98, 102)
	now := bars[3].ClosedAt
	want := []engine.DailyCheck{
		{Date: bars[2].Date, ClosedAt: bars[2].ClosedAt, Matched: true,
			Values: map[string]any{"condition.left": 101.0, "condition.right": 100.0}},
		{Date: bars[3].Date, ClosedAt: now},
	}
	for _, tc := range []struct {
		name, cursor string
		createdAt    time.Time
	}{
		{"activation", "", bars[1].ClosedAt},
		{"cursor", bars[1].Date, bars[0].ClosedAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			window, err := pendingDaily(t.Context(), bars, tc.cursor, tc.createdAt, now)
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.root.dailyChecks(t.Context(), window, nil, nil)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, %v, want %+v", got, err, want)
			}
		})
	}
	// A live source may skip the fetch entirely between closes.
	for _, history := range [][]engine.DailyBar{nil, bars} {
		got, err := pendingDaily(t.Context(), history, bars[3].Date, bars[0].ClosedAt, now)
		if err != nil || got.first != len(got.bars) {
			t.Fatalf("unexpected checks between closes: %+v, %v", got, err)
		}
	}
}

func TestDailyChecksFailures(t *testing.T) {
	bars := sessions(101, 102, 103)
	now := bars[2].ClosedAt
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := pendingDaily(ctx, bars, "", time.Time{}, now); got.bars != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %+v, %v", got, err)
	}
	gap := []engine.DailyBar{bars[0], bars[2]}
	if got, err := pendingDaily(t.Context(), gap, bars[1].Date, time.Time{}, now); got.bars != nil || !errors.Is(err, engine.ErrUnavailable) {
		t.Fatalf("missing cursor: %+v, %v", got, err)
	}
	for _, closeTime := range []time.Time{{}, bars[0].ClosedAt, bars[1].ClosedAt} {
		bars[2].ClosedAt = closeTime
		if got, err := pendingDaily(t.Context(), bars, "", time.Time{}, now); got.bars != nil || !errors.Is(err, engine.ErrUnavailable) {
			t.Fatalf("invalid close %v returned partial checks: %+v, %v", closeTime, got, err)
		}
	}
}

func TestDailyPollCatchUp(t *testing.T) {
	const raw = `{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"atr","interval":"1day","time_period":20}}}`
	bars := sessions(99, 101, 103, 98, 104, 99, 105)
	for i := range bars {
		bars[i].Values = map[string]float64{"condition.right": 100}
	}
	cursor := map[string]string{"B": bars[2].Date}
	store := &scheduledStore{saved: make(map[string][]engine.DailyCheck), rules: []engine.ScheduledRule{
		{Rule: replayRule(raw, "A", "B").rule, CreatedAt: bars[0].ClosedAt, DailyDates: cursor},
	}}
	for _, skip := range []string{threshold, stream, news, field} {
		store.rules = append(store.rules, engine.ScheduledRule{Rule: replayRule(skip, "skip").rule})
	}
	blocked := true
	source := historyFunc(func(_ context.Context, symbol string, days int, req map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		if symbol == "skip" || req["condition.right"].Name != "atr" || req["condition.right"].Params["time_period"] != json.Number("20") {
			t.Fatalf("unexpected fetch %s %v", symbol, req)
		}
		if blocked && symbol == "A" {
			return nil, errors.New("429")
		}
		return bars[max(0, len(bars)-days-1):], nil
	})
	// A temporary failure on A does not block B. Ignore B's cursor date
	// and defer the final session until its actual close.
	now := bars[5].ClosedAt
	err := NewWithDaily(store, source).pollDaily(t.Context(), store, now)
	bChecks := store.saved["rB"]
	if !errors.Is(err, engine.ErrUnavailable) || len(store.saved["rA"]) != 0 || len(bChecks) != 3 || bChecks[0].Date != bars[3].Date || bChecks[0].Matched || !bChecks[1].Matched || bChecks[2].Matched {
		t.Fatalf("after outage: %v, %v", store.saved, err)
	}
	blocked = false
	cursor["B"] = bars[5].Date
	if err := NewWithDaily(store, source).pollDaily(t.Context(), store, now); err != nil {
		t.Fatal(err)
	}
	checks := store.saved["rA"]
	if len(store.saved["rB"]) != 3 || len(checks) != 5 {
		t.Fatalf("catch-up: %v", store.saved)
	}
	for i, matched := range []bool{true, false, false, true, false} {
		if check := checks[i]; check.Matched != matched || check.Date != bars[i+1].Date || check.ClosedAt != bars[i+1].ClosedAt {
			t.Fatalf("unexpected check %d: %+v", i, check)
		}
	}
	if !maps.Equal(checks[0].Values, map[string]any{"condition.left": 101.0, "condition.right": 100.0}) {
		t.Fatal(checks[0].Values)
	}
}

func TestRunDailyCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := &scheduledStore{rules: []engine.ScheduledRule{{Rule: replayRule(daily, "A", "B").rule}}, saved: make(map[string][]engine.DailyCheck)}
	s := NewWithDaily(store, historyFunc(func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		if symbol != "A" {
			t.Fatal("fetch after cancellation")
		}
		cancel()
		return sessions(105), nil
	}))
	if err := s.RunDaily(ctx); !errors.Is(err, context.Canceled) || len(store.saved) != 0 {
		t.Fatal(err, store.saved)
	}
}

func TestDailyRecoveryBeyondDefaultWindow(t *testing.T) {
	bars := sessions(make([]float64, 65)...)
	for i := range bars {
		bars[i].Values = map[string]float64{"condition.left": 21}
	}
	store := &scheduledStore{
		rules: []engine.ScheduledRule{{
			Rule: replayRule(daily, "A").rule, CreatedAt: bars[0].ClosedAt,
			DailyDates: map[string]string{"A": bars[1].Date},
		}},
		saved: make(map[string][]engine.DailyCheck),
	}
	// The committed day proves that a response starting later cannot be a
	// complete short history. Wait for the full page before moving forward.
	history := bars[32:]
	source := historyFunc(func(_ context.Context, _ string, days int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		return history[max(0, len(history)-days-1):], nil
	})
	now := bars[len(bars)-1].ClosedAt
	if err := NewWithDaily(store, source).pollDaily(t.Context(), store, now); !errors.Is(err, engine.ErrUnavailable) || len(store.saved) != 0 {
		t.Fatalf("advanced across a gap: %v, %v", store.saved, err)
	}
	history = bars
	if err := NewWithDaily(store, source).pollDaily(t.Context(), store, now); err != nil {
		t.Fatal(err)
	}
	checks := store.saved["rA"]
	if len(checks) != len(bars)-2 {
		t.Fatalf("got %d checks, want %d", len(checks), len(bars)-2)
	}
	for i, check := range checks {
		if !check.Matched || check.Date != bars[i+2].Date {
			t.Fatalf("unexpected check %d: %+v", i, check)
		}
	}
}

func TestDailyUndefinedOperands(t *testing.T) {
	const left = "condition.any[1].left"
	raw := `{"any":[` + threshold + `,` + daily + `]}`
	for _, values := range []map[string]float64{nil, {left: math.NaN()}, {left: math.Inf(1)}, {left: math.Inf(-1)}} {
		bars := sessions(101, 99, 99)
		bars[0].Values, bars[1].Values = values, values
		bars[2].Values = map[string]float64{left: 0}
		svc := NewWithDaily(replayRule(raw, "A"), historyFunc(func(context.Context, string, int, map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
			return bars, nil
		}))
		got, err := svc.Backtest(t.Context(), "u", "r", 3)
		// Price fires on day one. The undefined RSI is false on day two,
		// so a genuine zero RSI can fire on day three.
		if err != nil || len(got) != 2 || got[0].Date != bars[0].Date || got[1].Date != bars[2].Date || got[1].Values[left] != 0.0 {
			t.Fatalf("values %v: got %+v, %v", values, got, err)
		}
		if value, present := got[0].Values[left]; !present || value != nil {
			t.Fatalf("expected explicit null at %s: %v", left, got[0].Values)
		}
	}
}

func TestStoredBatchSymbolNeverReachesHistory(t *testing.T) {
	const batch = "AAPL,MSFT"
	stored := replayRule(daily, "BTC/USD", batch)
	store := &scheduledStore{
		Store: stored,
		rules: []engine.ScheduledRule{{Rule: stored.rule}},
		saved: make(map[string][]engine.DailyCheck),
	}
	bars := sessions(101)
	var calls []string
	svc := NewWithDaily(store, historyFunc(func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		calls = append(calls, symbol)
		return bars, nil
	}))
	_, err := svc.Backtest(t.Context(), "u", "r", 1)
	assertInvalid(t, err, "symbols[1]")
	if len(calls) != 0 {
		t.Fatalf("backtest fetched history before validating all symbols: %v", calls)
	}
	if err := svc.pollDaily(t.Context(), store, bars[0].ClosedAt); err != nil || !reflect.DeepEqual(calls, []string{"BTC/USD"}) {
		t.Fatalf("daily history calls %v, error %v", calls, err)
	}
}

func TestDailyPollIsolatesLegacyAndSourceFailures(t *testing.T) {
	raw := `{"any":[` + threshold + `,` + daily + `]}`
	legacy := indicator(`"name":"retired_method","interval":"1day"`)
	store := &scheduledStore{
		rules: []engine.ScheduledRule{
			{Rule: replayRule(legacy, "legacy").rule},
			{Rule: replayRule(`{"left":{"field":"API_USAGE.x"},"op":"gt","right":{"value":0}}`, "legacy").rule},
			{Rule: replayRule(raw, "A", "B").rule},
		},
		saved: make(map[string][]engine.DailyCheck),
	}
	bars := sessions(101)
	blocked := true
	svc := NewWithDaily(store, historyFunc(func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		if symbol == "legacy" {
			t.Fatal("legacy indicator reached the source")
		}
		if symbol == "A" && blocked {
			return bars, errors.New("provider timeout")
		}
		return bars, nil
	}))
	if err := svc.pollDaily(t.Context(), store, bars[0].ClosedAt); !errors.Is(err, engine.ErrUnavailable) || len(store.saved["rA"]) != 0 {
		t.Fatalf("advanced on source error: %v, %v", store.saved, err)
	}
	checks := store.saved["rB"]
	if len(checks) != 1 || !checks[0].Matched {
		t.Fatalf("valid sibling was blocked: %v", store.saved)
	}
	if v, ok := checks[0].Values["condition.any[1].left"]; !ok || v != nil {
		t.Fatal(checks[0].Values)
	}
	blocked = false
	store.rules[2].DailyDates = map[string]string{"B": bars[0].Date}
	if err := svc.pollDaily(t.Context(), store, bars[0].ClosedAt); err != nil || len(store.saved["rA"]) != 1 || len(store.saved["rB"]) != 1 {
		t.Fatalf("legacy rule blocked recovery: %v, %v", store.saved, err)
	}
}
