package service

import (
	"context"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	a     = "EVAL:A"
	b     = "EVAL:B"
	start = "2026-01-01T00:00:00Z"
	next  = "2026-01-01T00:00:01Z"
)

// Keep writes private until the callback succeeds. Constructing another
// Service with this store simulates reloading committed state between requests.
type batchStore struct {
	engine.Store
	states map[string]*engine.StreamState
	alerts []engine.Alert
	emit   func(engine.Alert) error
	calls  int
}

func (s *batchStore) Process(_ context.Context, symbols []string, apply func(map[string]*engine.StreamState, func(engine.Alert) error) error) error {
	s.calls++
	if !slices.IsSorted(symbols) || len(slices.Compact(slices.Clone(symbols))) != len(symbols) {
		return errors.New("expected unique, sorted symbols")
	}
	states := make(map[string]*engine.StreamState)
	for _, symbol := range symbols {
		state := &engine.StreamState{}
		if old := s.states[symbol]; old != nil {
			state.Rules = slices.Clone(old.Rules)
			if old.Last != nil {
				tick := *old.Last
				state.Last = &tick
			}
		}
		states[symbol] = state
	}
	var alerts []engine.Alert
	err := apply(states, func(alert engine.Alert) error {
		if s.emit != nil {
			if err := s.emit(alert); err != nil {
				return err
			}
		}
		alerts = append(alerts, alert)
		return nil
	})
	if err != nil {
		return err
	}
	for key, state := range states {
		s.states[key] = state
	}
	s.alerts = append(s.alerts, alerts...)
	return nil
}

func active(id, cond string) engine.ActiveRule {
	return engine.ActiveRule{Rule: engine.Rule{ID: id, Condition: []byte(cond)}, UserID: "user-" + id}
}

func batchWith(cond string) *batchStore {
	return &batchStore{states: map[string]*engine.StreamState{a: {Rules: []engine.ActiveRule{active("1", cond)}}}}
}

func tick(symbol string, price float64, ts string) engine.Tick {
	return engine.Tick{Symbol: symbol, Price: price, Timestamp: ts}
}

func submit(t *testing.T, store *batchStore, ticks ...engine.Tick) {
	t.Helper()
	if err := New(store).Submit(t.Context(), ticks); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorsAndRootTransitions(t *testing.T) {
	prices := []float64{99, 100, 101, 100, 100, 99, 101, 99}
	below := strings.Replace(crossing, "crosses_above", "crosses_below", 1)
	leftConstant := `{"left":{"value":100},"op":"crosses_below","right":{"price":{}}}`
	for _, tc := range []struct {
		name, cond string
		prices     []float64
		want       []int
	}{
		{"gt", threshold, prices, []int{3, 7}},
		{"gte", strings.Replace(threshold, "gt", "gte", 1), prices, []int{2, 7}},
		{"lt", strings.Replace(threshold, "gt", "lt", 1), prices, []int{1, 6, 8}},
		{"lte", strings.Replace(threshold, "gt", "lte", 1), prices, []int{1, 4, 8}},
		{"above", crossing, prices, []int{3, 7}},
		{"below", below, prices, []int{6, 8}},
		{"price right", leftConstant, prices, []int{3, 7}},
		{"no predecessor", crossing, []float64{101, 102}, nil},
		{"full precision", strings.Replace(crossing, "100", "1.0925", 1), []float64{1.09251, 1.09250, 1.09250, 1.092501, 1.092499}, []int{4}},
		{"threshold first", threshold, []float64{101, 101, 102}, []int{1}},
		{"constant sibling", `{"all":[` + constant + `,` + threshold + `]}`, []float64{99, 101, 102, 98, 105}, []int{2, 5}},
		{"alternating crossings", `{"any":[` + crossing + `,` + below + `]}`, []float64{99, 101, 99, 101, 101, 99}, []int{2, 6}},
		{"blocked crossing", `{"all":[{"left":{"price":{}},"op":"lt","right":{"value":105}},` + crossing + `]}`, []float64{99, 106, 104}, nil},
		{"nested", `{"any":[{"left":{"price":{}},"op":"lt","right":{"value":100}},{"all":[` + crossing + `]},` + strings.Replace(threshold, "100", "101", 1) + `]}`, []float64{99, 101, 102, 100, 101}, []int{1, 5}},
		{"self equality", `{"left":{"price":{}},"op":"gte","right":{"price":{}}}`, prices, []int{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := batchWith(tc.cond)
			var got []int
			for i, price := range tc.prices {
				submit(t, store, tick(a, price, start))
				if len(store.alerts) > len(got) {
					got = append(got, i+1)
				}
			}
			if !slices.Equal(got, tc.want) || len(got) != len(store.alerts) {
				t.Fatalf("firings %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEqualTimestampsAndSnapshots(t *testing.T) {
	cond := `{"any":[` + threshold + `,{"all":[` + constant + `,` + crossing + `]}]}`
	store := batchWith(cond)
	store.states[a].Rules = append(store.states[a].Rules, active("2", crossing))
	store.states[b] = &engine.StreamState{Rules: []engine.ActiveRule{active("1", cond)}}
	const local = "2126-01-01T01:02:03.123456789012300+01:00"
	const utc = "2126-01-01T00:02:03.1234567890123Z"
	ticks := []engine.Tick{tick(b, 103, local), tick(a, 101, local), tick(a, 102, utc), tick(a, -1, utc), tick(a, 0, utc), tick(a, 105, utc)}
	submit(t, store, ticks...)
	if len(store.alerts) != 4 || ticks[0].Timestamp != local {
		t.Fatalf("alerts %+v, input %+v", store.alerts, ticks)
	}
	for i, want := range []string{"1", "1", "1", "2"} {
		got := store.alerts[i]
		if got.RuleID != want || got.UserID != "user-"+want || got.TriggeredAt != utc || got.DetectedAt.IsZero() || got.DetectedAt.Location() != time.UTC || got.DetectedAt.Nanosecond()%1000 != 0 {
			t.Fatalf("alert %d: %+v", i, got)
		}
	}
	want := map[string]any{"condition.any[0].left": 101.0, "condition.any[0].right": 100.0,
		"condition.any[1].all[0].left": -0.015, "condition.any[1].all[0].right": 0.0,
		"condition.any[1].all[1].left": 101.0, "condition.any[1].all[1].right": 100.0}
	if store.alerts[0].Symbol != b || store.alerts[1].Symbol != a || !reflect.DeepEqual(store.alerts[1].Values, want) {
		t.Fatalf("expected all operand paths, got %+v", store.alerts)
	}
	if got := store.states[a].Observations; len(got) != 5 || got[0].Timestamp != utc || got[4].Price != 105 {
		t.Fatalf("observations %+v", got)
	}
}

func TestRejectedBatchDoesNotSeedNewRule(t *testing.T) {
	store := &batchStore{states: make(map[string]*engine.StreamState)}
	submit(t, store, tick(a, 99, start))
	if !slices.Equal(store.states[a].Observations, []engine.Tick{tick(a, 99, start)}) {
		t.Fatal("missing tick before activation")
	}
	err := New(store).Submit(t.Context(), []engine.Tick{tick(a, 101, next), tick(b, 42, next), tick(a, 98, start)})
	assertInvalid(t, err, "ticks[2].timestamp")
	if store.states[b] != nil || store.states[a].Last.Price != 99 {
		t.Fatalf("unexpected state after rollback: %+v", store.states)
	}
	store.states[a].Rules = []engine.ActiveRule{active("1", crossing)}
	submit(t, store, tick(a, 101, next))
	if len(store.alerts) != 1 || store.alerts[0].TriggeredAt != next {
		t.Fatalf("no crossing after activation: %+v", store.alerts)
	}
}

func TestOrderingPreservesSubNanoseconds(t *testing.T) {
	store := batchWith(threshold)
	submit(t, store, tick(a, 99, "2026-01-01T00:00:00.123456789002Z"))
	err := New(store).Submit(t.Context(), []engine.Tick{tick(b, 100, start), tick(a, 101, "2026-01-01T01:00:00.123456789001+01:00")})
	assertInvalid(t, err, "ticks[1].timestamp")
	if len(store.alerts) != 0 || store.states[b] != nil || store.states[a].Last.Price != 99 {
		t.Fatal("rejected batch changed state")
	}
	submit(t, store, tick(a, 101, "2026-01-01T00:00:00.1234567890021Z"))
	if len(store.alerts) != 1 || store.alerts[0].TriggeredAt != "2026-01-01T00:00:00.1234567890021Z" {
		t.Fatal(store.alerts)
	}
}

func TestEvalSuffixesHaveIndependentState(t *testing.T) {
	const lower = "EVAL:a"
	store := batchWith(threshold)
	store.states[lower] = &engine.StreamState{Rules: []engine.ActiveRule{active("1", threshold)}}
	submit(t, store, tick(a, 101, next), tick(lower, 101, start), tick(a, 102, next))
	if len(store.alerts) != 2 || store.alerts[0].Symbol != a || store.alerts[1].Symbol != lower {
		t.Fatalf("unexpected alerts %+v", store.alerts)
	}
}

func TestInputChecksBeforeStorage(t *testing.T) {
	store := batchWith(threshold)
	submit(t, store)
	for _, bad := range []engine.Tick{
		tick(" EVAL:A", 1, start), tick("EVAL:A ", 1, start),
		tick("eval:A", 1, start), tick("Eval:A", 1, start),
		tick("AAPL", 1, start), tick("EVAL: ", 1, start), tick(a, math.NaN(), start),
		tick(a, math.Inf(-1), start), tick(a, 1, "2026-12-01"),
	} {
		err := New(store).Submit(t.Context(), []engine.Tick{tick(a, 101, start), bad})
		assertInvalid(t, err, "ticks[1]")
	}
	if store.calls != 0 {
		t.Errorf("unexpected Process calls %d", store.calls)
	}
}

const intradaySMA = `{"left":{"indicator":{"name":"sma","interval":"1min"}},"op":"gt","right":{"value":1}}`

func TestInjectedIntradayRulesDoNotBlockPrices(t *testing.T) {
	sma := active("sma", intradaySMA)
	sma.Latched = true
	mixed := active("mixed", `{"any":[`+threshold+`,`+stream+`]}`)
	mixed.UserID = sma.UserID
	price := active("price", threshold)
	cross := active("cross", crossing)
	cross.UserID = price.UserID
	store := &batchStore{states: map[string]*engine.StreamState{
		a: {Rules: []engine.ActiveRule{sma, price, mixed, cross}},
		b: {Rules: []engine.ActiveRule{price}},
	}}

	submit(t, store, tick(a, 99, start), tick(b, 102, start), tick(a, 101, next))
	if len(store.alerts) != 3 {
		t.Fatalf("unexpected alerts: %+v", store.alerts)
	}
	for i, want := range []struct{ symbol, id string }{{b, price.ID}, {a, price.ID}, {a, cross.ID}} {
		got := store.alerts[i]
		if got.UserID != price.UserID || got.Symbol != want.symbol || got.RuleID != want.id {
			t.Fatalf("alert %d: %+v", i, got)
		}
	}
	// A true price branch of any must not activate an incomplete rule.
	submit(t, store, tick(a, 103, next), tick(b, 104, next))
	rules := store.states[a].Rules
	if len(store.alerts) != 3 || !reflect.DeepEqual(rules[0], sma) || !reflect.DeepEqual(rules[2], mixed) ||
		!rules[1].Latched || rules[3].Latched || !store.states[b].Rules[0].Latched {
		t.Fatalf("unexpected latches or duplicate alerts: %+v, %+v", rules, store.alerts)
	}
}

func TestInjectedIndicatorOnlyKeepsHistoryAndPredecessor(t *testing.T) {
	store := batchWith(intradaySMA)
	history := []engine.Tick{tick(a, 101, start), tick(a, 99, next)}
	submit(t, store, history...)
	state := store.states[a]
	if len(store.alerts) != 0 || state.Rules[0].Latched || !slices.Equal(state.Observations, history) ||
		state.Last == nil || *state.Last != history[1] {
		t.Fatalf("indicator-only state: %+v, alerts: %+v", state, store.alerts)
	}

	state.Rules = append(state.Rules, active("cross", crossing))
	store.states[b] = &engine.StreamState{Rules: []engine.ActiveRule{active("price", threshold)}}
	err := New(store).Submit(t.Context(), []engine.Tick{tick(b, 102, next), tick(a, 101, start)})
	assertInvalid(t, err, "ticks[1].timestamp")
	if len(store.alerts) != 0 || store.states[b].Last != nil || store.states[b].Rules[0].Latched ||
		!slices.Equal(store.states[a].Observations, history) || *store.states[a].Last != history[1] {
		t.Fatal("timestamp regression changed committed state")
	}

	submit(t, store, tick(a, 103, next))
	if len(store.alerts) != 1 || store.alerts[0].RuleID != "cross" || store.alerts[0].Values["condition.left"] != 103.0 {
		t.Fatalf("expected only the new crossing from 99 to 103: %+v", store.alerts)
	}
}

func TestEmissionFailureAndCancellation(t *testing.T) {
	for _, cancelAfterEmit := range []bool{false, true} {
		store := batchWith(threshold)
		ctx, cancel := context.WithCancel(t.Context())
		writes := 0
		failure := errors.New("write failed")
		want := failure
		if cancelAfterEmit {
			want = context.Canceled
		}
		store.emit = func(engine.Alert) error {
			writes++
			if writes == 2 {
				if !cancelAfterEmit {
					return failure
				}
				cancel()
			}
			return nil
		}
		ticks := []engine.Tick{tick(a, 101, start), tick(a, 0, start), tick(a, 102, start), tick(a, 0, start), tick(a, 103, start)}
		err := New(store).Submit(ctx, ticks)
		cancel()
		if !errors.Is(err, want) || writes != 2 || len(store.alerts) != 0 || store.states[a].Last != nil || store.states[a].Rules[0].Latched {
			t.Fatalf("want rollback after second emission, got %v after %d", err, writes)
		}
		store.emit = nil
		submit(t, store, ticks...)
		if len(store.alerts) != 3 {
			t.Fatalf("retry produced %d alerts", len(store.alerts))
		}
	}
}
func TestEventTimestampFormatting(t *testing.T) {
	for input, want := range map[string]string{
		"2026-01-01T01:00:00+01:00":      start,
		"2025-12-31T23:00:00.1200-01:00": "2026-01-01T00:00:00.120Z",
		"2026-01-01T00:00:00.12001Z":     "2026-01-01T00:00:00.120010Z",
		"2026-01-01T00:00:00.120001001Z": "2026-01-01T00:00:00.120001001Z",
	} {
		store := batchWith(threshold)
		submit(t, store, tick(a, 101, input))
		if len(store.alerts) != 1 || store.alerts[0].TriggeredAt != want || store.states[a].Last.Timestamp != want {
			t.Fatalf("want %s, got %+v and %v", want, store.alerts, store.states[a].Last)
		}
	}
}

func TestInjectedLegacyInputsPreserveRulePositions(t *testing.T) {
	legacy := active("old", indicator(`"name":"sma","interval":"1min","retired_param":1`))
	legacy.Latched = true
	unknown := active("retired", indicator(`"name":"retired_method","interval":"1day"`))
	store := batchWith(threshold)
	retiredField := active("old-field", strings.Replace(field, "earnings.", "api_usage.", 1))
	store.states[a].Rules = append(store.states[a].Rules, legacy, active("cross", crossing), unknown, retiredField)
	store.states[b] = &engine.StreamState{Rules: []engine.ActiveRule{legacy, active("other", threshold)}}

	submit(t, store, tick(a, 99, start), tick(b, 101, start), tick(a, 101, next))
	var fired []string
	for _, alert := range store.alerts {
		fired = append(fired, alert.RuleID)
	}
	if !slices.Equal(fired, []string{"other", "1", "cross"}) {
		t.Fatalf("unexpected alerts %v", fired)
	}
	if !reflect.DeepEqual(store.states[a].Rules[1], legacy) || !reflect.DeepEqual(store.states[b].Rules[0], legacy) ||
		!reflect.DeepEqual(store.states[a].Rules[3], unknown) || !reflect.DeepEqual(store.states[a].Rules[4], retiredField) || store.states[a].Last.Price != 101 {
		t.Fatalf("legacy state changed or valid tick was lost: %+v", store.states)
	}
}

func TestInjectedLegacyDoesNotMaskOtherFailures(t *testing.T) {
	for _, raw := range []string{
		`{"left":`, strings.Replace(threshold, "gt", "unknown", 1),
		indicator(`"name":"sma","interval":"1min","time_period":false`),
		daily, news, field,
	} {
		store := batchWith(threshold)
		old := indicator(`"name":"sma","interval":"1min","old":1`)
		store.states[a].Rules = append(store.states[a].Rules, active("old", old), active("blocked", raw))
		err := New(store).Submit(t.Context(), []engine.Tick{tick(a, 101, start)})
		if !errors.Is(err, engine.ErrUnavailable) || len(store.alerts) != 0 || store.states[a].Last != nil {
			t.Fatalf("expected complete rollback for %s: %v, %v", raw, err, store.alerts)
		}
	}
}
