package service

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

// F03: numeric provider data must not turn a fund into a reporting company.
func TestETFEarningsLiveAndReplay(t *testing.T) {
	const raw = `{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":0}}`
	types := map[string]string{"SPY": "ETF", "QQQ": "ETF", "AAPL": "Common Stock", "OTHER": ""}
	surprise := map[string]float64{"SPY": 13.45, "QQQ": 6.02, "AAPL": 6.06, "OTHER": 2}
	calls := map[string]int{}
	src := fieldHistory{
		historyFunc: func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
			bars := sessions(101)
			bars[0].InstrumentType = types[symbol]
			return bars, nil
		},
		fields: func(symbol string, requests map[string]engine.FieldRequest) (map[string]float64, error) {
			calls[symbol]++
			return map[string]float64{"condition.left": surprise[symbol]}, nil
		},
	}
	rule := replayRule(raw, "SPY", "AAPL", "QQQ", "OTHER")
	alerts, err := NewWithDaily(rule, src).Backtest(t.Context(), "u", "r", 30)
	if err != nil || len(alerts) != 2 {
		t.Fatalf("replay: %+v, %v", alerts, err)
	}
	for _, a := range alerts {
		if types[a.Symbol] == "ETF" || a.Values["condition.left"] != surprise[a.Symbol] {
			t.Fatalf("unexpected alert: %+v", a)
		}
	}
	now := sessions(101)[0].ClosedAt
	store := &scheduledStore{rules: []engine.ScheduledRule{{Rule: rule.rule, CreatedAt: now.Add(-time.Hour)}}, saved: make(map[string][]engine.DailyCheck)}
	if err := NewWithDaily(store, src).pollDaily(t.Context(), store, now); err != nil {
		t.Fatal(err)
	}
	for symbol, kind := range types {
		checks := store.saved["r"+symbol]
		if len(checks) != 1 || checks[0].Matched != (kind != "ETF") || checks[0].Fields == nil {
			t.Fatalf("%s: %+v", symbol, checks)
		}
		if kind == "ETF" && len(checks[0].Fields) != 0 {
			t.Fatalf("expected empty snapshot for %s: %+v", symbol, checks)
		}
	}
	if !maps.Equal(calls, map[string]int{"AAPL": 2, "OTHER": 2}) {
		t.Fatalf("field calls: %v", calls)
	}
}

func TestETFMixedEndpoints(t *testing.T) {
	const raw = `{"any":[{"left":{"value":0},"op":"lt","right":{"field":"earnings.earnings.0.eps_actual"}},{"left":{"field":"statistics.ratio"},"op":"gt","right":{"value":1}},` + threshold + `]}`
	const missing, ratio = "condition.any[0].right", "condition.any[1].left"
	bars := sessions(101)
	bars[0].InstrumentType = "ETF"
	blocked := true
	src := fieldHistory{fixedHistory(bars), func(_ string, req map[string]engine.FieldRequest) (map[string]float64, error) {
		if len(req) != 1 || req[ratio].Endpoint != "statistics" {
			t.Fatalf("unexpected requests: %+v", req)
		}
		if blocked {
			return nil, errors.New("timeout")
		}
		// Even a source returning extra cached data cannot restore earnings.
		return map[string]float64{missing: 12, ratio: 3}, nil
	}}
	rule := replayRule(raw, "FUND")
	replay := NewWithDaily(rule, src)
	store := &scheduledStore{rules: []engine.ScheduledRule{{Rule: rule.rule}}, saved: make(map[string][]engine.DailyCheck)}
	live := NewWithDaily(store, src)
	now := bars[0].ClosedAt
	if _, err := replay.Backtest(t.Context(), "u", "r", 1); err != engine.ErrUnavailable {
		t.Fatalf("replay error: %v", err)
	}
	if err := live.pollDaily(t.Context(), store, now); err != engine.ErrUnavailable || len(store.saved) != 0 {
		t.Fatalf("live: %+v, %v", store.saved, err)
	}
	blocked = false
	alerts, err := replay.Backtest(t.Context(), "u", "r", 1)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("replay: %+v, %v", alerts, err)
	}
	if err := live.pollDaily(t.Context(), store, now); err != nil {
		t.Fatal(err)
	}
	checks := store.saved["rFUND"]
	if len(checks) != 1 || !checks[0].Matched || !maps.Equal(checks[0].Fields, map[string]float64{ratio: 3}) {
		t.Fatalf("live: %+v", checks)
	}
	for _, values := range []map[string]any{alerts[0].Values, checks[0].Values} {
		if value, ok := values[missing]; !ok || value != nil || values[ratio] != 3.0 {
			t.Fatalf("snapshot: %v", values)
		}
	}
}

func TestReplaySkipsFieldsWithoutClosedBars(t *testing.T) {
	const raw = `{"left":{"field":"statistics.ratio"},"op":"gt","right":{"value":1}}`
	calls := map[string]int{}
	src := fieldHistory{
		historyFunc: func(_ context.Context, symbol string, _ int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
			if symbol == "A" {
				return nil, nil
			}
			return sessions(101), nil
		},
		fields: func(symbol string, _ map[string]engine.FieldRequest) (map[string]float64, error) {
			calls[symbol]++
			if symbol == "A" {
				return nil, errors.New("unexpected field request")
			}
			return map[string]float64{"condition.left": 3}, nil
		},
	}
	alerts, err := NewWithDaily(replayRule(raw, "A", "B"), src).Backtest(t.Context(), "u", "r", 1)
	if err != nil || len(alerts) != 1 || alerts[0].Symbol != "B" || !maps.Equal(calls, map[string]int{"B": 1}) {
		t.Fatalf("alerts: %+v, error: %v, field calls: %v", alerts, err, calls)
	}
}
