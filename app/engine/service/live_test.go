package service

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

func TestLiveSymbolsExcludeInvalidStoredSymbols(t *testing.T) {
	rule := engine.Rule{Symbols: []string{"Brk.B", "AAPL,MSFT", "eval:A", "Eval:A", "eVaL:a", " EVAL:B", "EVAL:a", "eval"}, Condition: []byte(threshold)}
	got, err := New(nil).LiveSymbols([]engine.ScheduledRule{{Rule: rule}})
	if err != nil || !slices.Equal(got, []string{"Brk.B", "eval"}) {
		t.Fatalf("subscriptions %v, error %v", got, err)
	}
}

func TestLiveClocksAndLatches(t *testing.T) {
	rules := []engine.ScheduledRule{
		{Rule: engine.Rule{ID: "daily", Symbols: []string{"AAPL"}, Condition: []byte(`{"left":{"price":{}},"op":"lt","right":{"indicator":{"name":"sma","interval":"1day"}}}`)}},
		{Rule: engine.Rule{ID: "threshold", Symbols: []string{"BTC/USD", "EVAL:TEST"}, Condition: []byte(`{"left":{"price":{}},"op":"gt","right":{"value":100}}`)}},
		{Rule: engine.Rule{ID: "news", Symbols: []string{"MSFT"}, Condition: []byte(`{"news":{}}`)}},
		{Rule: engine.Rule{ID: "hour", Symbols: []string{"EUR/USD"}, Condition: []byte(`{"left":{"indicator":{"name":"rsi","interval":"1h"}},"op":"gt","right":{"value":20}}`)}},
		{Rule: engine.Rule{ID: "cross", Symbols: []string{"BTC/USD"}, Condition: []byte(`{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}`)}},
	}
	svc := New(nil)
	got, err := svc.LiveSymbols(rules)
	if err != nil || !slices.Equal(got, []string{"BTC/USD", "EUR/USD"}) {
		t.Fatalf("subscriptions %v, error %v", got, err)
	}
	// The repository owns membership. Simulate all rule types sharing BTC.
	state := &engine.StreamState{Last: &engine.Tick{Symbol: "BTC/USD", Price: 99}}
	for i, r := range rules {
		state.Rules = append(state.Rules, engine.ActiveRule{Rule: r.Rule, UserID: r.ID, Latched: i == 0 || i == 3})
	}
	apply := svc.LiveBatch(t.Context())
	input := engine.LiveTick{Symbol: "BTC/USD", Price: 101, ReceivedAt: time.Date(2026, 12, 12, 12, 35, 10, 106000000, time.UTC)}
	input.Minute = input.ReceivedAt.Add(-time.Minute).Truncate(time.Minute)
	rejected := errors.New("cannot save alert")
	err = apply(input, state, func(engine.Alert) error { return rejected })
	if !errors.Is(err, rejected) || state.Last.Price != 99 || state.Rules[1].Latched {
		t.Fatalf("failed emission changed state, error %v", err)
	}
	var fired []string
	emit := func(a engine.Alert) error {
		if a.UserID != a.RuleID || a.TriggeredAt != "2026-12-12T12:35:10.106000Z" || a.Values["condition.left"] != 101.0 {
			t.Errorf("wrong receipt or snapshot: %+v", a)
		}
		fired = append(fired, a.RuleID)
		return nil
	}
	for range 2 {
		if err := apply(input, state, emit); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(fired, []string{"threshold", "cross"}) || len(state.Observations) != 2 || state.Last.Price != 101 {
		t.Fatalf("firings %v, observations %+v", fired, state.Observations)
	}
	for i, want := range []bool{true, true, false, true, false} {
		if r := state.Rules[i]; r.ID != rules[i].ID || r.Latched != want {
			t.Fatalf("rule %d changed order or latch: %+v", i, r)
		}
	}
}

func TestLiveGapAndQuietInterval(t *testing.T) {
	state := &engine.StreamState{
		Last:  &engine.Tick{Symbol: "BTC/USD", Price: 99},
		Rules: []engine.ActiveRule{active("threshold", threshold), active("cross", crossing)},
	}
	at := time.Date(2026, 12, 12, 12, 35, 10, 0, time.UTC)
	for i, step := range []struct {
		price float64
		gap   bool
		want  []string
	}{
		{101, true, []string{"threshold"}},
		{104, true, nil},
		{98, false, nil},
		{103, false, []string{"threshold", "cross"}},
	} {
		// Each delivery is a separate transaction. Long silence by itself
		// does not invalidate the pair from 98 to 103.
		receipt := at.Add(time.Duration(i) * time.Hour)
		input := engine.LiveTick{Symbol: "BTC/USD", Price: step.price, Gap: step.gap,
			ReceivedAt: receipt, Minute: receipt.Truncate(time.Minute)}
		var got []string
		err := New(nil).LiveBatch(t.Context())(input, state, func(alert engine.Alert) error {
			got = append(got, alert.RuleID)
			return nil
		})
		if err != nil || !slices.Equal(got, step.want) || state.Last.Price != step.price {
			t.Fatalf("step %d: firings %v, want %v, last %+v, error %v", i, got, step.want, state.Last, err)
		}
	}
}

func TestLiveMinuteGuardDoesNotLimitInjection(t *testing.T) {
	const future = "2126-12-12T12:35:10Z"
	store := batchWith(crossing)
	submit(t, store, tick(a, 99, start))
	submit(t, store, tick(a, 101, future))
	if len(store.alerts) != 1 || store.alerts[0].TriggeredAt != future {
		t.Fatalf("future injection did not preserve the crossing: %+v", store.alerts)
	}
}

func TestLiveIncompatibleRuleIsolation(t *testing.T) {
	const legacy = `{"left":{"price":{}},"op":"gt","right":{"indicator":{"name":"private_legacy_name","interval":"1day"}}}`
	rules := []engine.ScheduledRule{
		{Rule: engine.Rule{ID: "private_id", Symbols: []string{"private_symbol"}, Condition: []byte(legacy)}},
		{Rule: engine.Rule{ID: "valid", Symbols: []string{"BTC/USD"}, Condition: []byte(crossing)}},
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	defer nextLiveWarning.Store(nextLiveWarning.Swap(0))

	svc := New(nil)
	state := &engine.StreamState{Rules: []engine.ActiveRule{
		{Rule: rules[0].Rule, Latched: true}, {Rule: rules[1].Rule},
	}}
	var fired []string
	for range 2 {
		symbols, err := svc.LiveSymbols(rules)
		if err != nil || !slices.Equal(symbols, []string{"BTC/USD"}) {
			t.Fatalf("subscriptions %v, error %v", symbols, err)
		}
		apply := svc.LiveBatch(t.Context())
		for _, price := range []float64{99, 101} {
			input := engine.LiveTick{Symbol: "BTC/USD", Price: price, ReceivedAt: time.Now().UTC()}
			if err := apply(input, state, func(a engine.Alert) error {
				fired = append(fired, a.RuleID)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !slices.Equal(fired, []string{"valid", "valid"}) || !state.Rules[0].Latched || state.Last.Price != 101 {
		t.Fatalf("unexpected firings or latches: %v, %+v", fired, state)
	}
	if strings.Count(logs.String(), "level=WARN") != 1 || strings.Contains(logs.String(), "private_") {
		t.Fatalf("expected one sanitized warning, got %q", logs.String())
	}
}
