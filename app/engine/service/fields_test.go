package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

type fieldHistory struct {
	historyFunc
	fields func(string, map[string]engine.FieldRequest) (map[string]float64, error)
}

func (h fieldHistory) Fields(_ context.Context, symbol string, requests map[string]engine.FieldRequest) (map[string]float64, error) {
	return h.fields(symbol, requests)
}

func fixedHistory(bars []engine.DailyBar) historyFunc {
	return func(context.Context, string, int, map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		return bars, nil
	}
}

func TestFieldRequests(t *testing.T) {
	raw := `{"any":[` + field + `,` + field + `,` + daily + `]}`
	c, err := compile([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	surprise := engine.FieldRequest{Endpoint: "earnings", Segments: []string{"earnings", "0", "surprise_prc"}}
	revenue := engine.FieldRequest{Endpoint: "stats", Segments: []string{"rows", "1", "Line-item", "Revenue (USD)"}}
	want := map[string]engine.FieldRequest{
		"condition.any[0].left": surprise, "condition.any[0].right": revenue,
		"condition.any[1].left": surprise, "condition.any[1].right": revenue,
	}
	if !reflect.DeepEqual(c.fields, want) || len(c.indicators) != 1 || c.indicators["condition.any[2].left"].Name != "rsi" {
		t.Fatalf("fields %+v, indicators %+v", c.fields, c.indicators)
	}
}

// FLD-03: treating an absent operand as zero would satisfy every operator
// somewhere in this sequence, including both crossing directions.
func TestFieldMissingEitherSide(t *testing.T) {
	bars := sessions(-1, 0, 1, -1)
	src := fieldHistory{fixedHistory(bars), func(string, map[string]engine.FieldRequest) (map[string]float64, error) {
		return nil, nil
	}}
	for _, op := range []string{"gt", "gte", "lt", "lte", "crosses_above", "crosses_below"} {
		left, right := `{"field":"e.missing"}`, `{"price":{}}`
		for range 2 {
			raw := fmt.Sprintf(`{"left":%s,"op":%q,"right":%s}`, left, op, right)
			got, err := NewWithDaily(replayRule(raw, "A"), src).Backtest(t.Context(), "u", "r", len(bars))
			if err != nil || len(got) != 0 {
				t.Fatalf("%s: %+v, %v", raw, got, err)
			}
			left, right = right, left
		}
	}
}

func TestFieldMissingAndZero(t *testing.T) {
	const le = `{"left":{"field":"e.x"},"op":"lte","right":{"value":0}}`
	const ge = `{"left":{"value":0},"op":"gte","right":{"field":"e.x"}}`
	for _, group := range []string{"any", "all"} {
		raw := fmt.Sprintf(`{"%s":[%s,%s,%s]}`, group, threshold, le, ge)
		left, right := "condition."+group+"[1].left", "condition."+group+"[2].right"
		for _, fields := range []map[string]float64{nil, {left: math.Inf(1), right: math.NaN()}, {left: 0, right: 0}} {
			src := fieldHistory{fixedHistory(sessions(101, 102)), func(string, map[string]engine.FieldRequest) (map[string]float64, error) {
				return fields, nil
			}}
			got, err := NewWithDaily(replayRule(raw, "A"), src).Backtest(t.Context(), "u", "r", 2)
			if err != nil {
				t.Fatal(err)
			}
			var want any
			if x, ok := fields[left]; ok && x == 0 {
				want = 0.0
			}
			if group == "all" && want == nil {
				if len(got) != 0 {
					t.Fatalf("missing field under all: %+v", got)
				}
				continue
			}
			if len(got) != 1 || got[0].Date != "2026-01-01" {
				t.Fatalf("expected a single firing on day one: %+v", got)
			}
			for _, path := range []string{left, right} {
				if value, ok := got[0].Values[path]; !ok || value != want {
					t.Fatalf("snapshot %v, want %s=%v", got[0].Values, path, want)
				}
			}
		}
	}
}

// FLD-04: pass only the saved date and fields to each new service instance.
// The comparison is skipped on day two but must seed day three anyway.
func TestLiveFieldPairsAcrossPolls(t *testing.T) {
	const left, right = "condition.all[1].left", "condition.all[1].right"
	bars := sessions(101, 99, 101, 101, 101, 101)
	for _, missing := range []map[string]float64{{right: 5}, {left: 5}, nil} {
		for _, op := range []string{"crosses_below", "crosses_above"} {
			raw := `{"all":[` + threshold + `,` + strings.Replace(field, "gt", op, 1) + `]}`
			rule := engine.ScheduledRule{Rule: replayRule(raw, "A").rule, CreatedAt: bars[0].ClosedAt.Add(-time.Hour)}
			pairs := []map[string]float64{{left: 5, right: 4}, {left: 5, right: 5}, {left: 5, right: 6}, missing, {left: 7, right: 5}, {left: 4, right: 5}}
			for i, pair := range pairs {
				store := &scheduledStore{rules: []engine.ScheduledRule{rule}, saved: make(map[string][]engine.DailyCheck)}
				src := fieldHistory{fixedHistory(bars[:i+1]), func(string, map[string]engine.FieldRequest) (map[string]float64, error) {
					return pair, nil
				}}
				err := NewWithDaily(store, src).pollDaily(t.Context(), store, bars[i].ClosedAt)
				if err != nil || len(store.saved["rA"]) != 1 {
					t.Fatalf("%s day %d: %+v, %v", op, i+1, store.saved, err)
				}
				check := store.saved["rA"][0]
				want := op == "crosses_below" && (i == 2 || i == 5)
				if check.Matched != want || check.Date != bars[i].Date || check.PreviousDate != rule.DailyDates["A"] ||
					check.Fields == nil || !maps.Equal(check.Fields, pair) {
					t.Fatalf("day four %v, %s day %d: %+v, want match %v and fields %v", missing, op, i+1, check, want, pair)
				}
				rule.DailyDates = map[string]string{"A": check.Date}
				rule.DailyFields = map[string]map[string]float64{"A": check.Fields}
			}
		}
	}
}

// FLD-05/06: one snapshot per symbol and replay, even for the predecessor.
func TestReplayFreezesFields(t *testing.T) {
	bars := sessions(99, 101, 99, 102)
	for _, tc := range []struct {
		name, raw, path string
		first, next     float64
	}{
		{"gate", `{"all":[{"left":{"field":"e.x"},"op":"gt","right":{"value":5}},` + crossing + `]}`, "condition.all[0].left", 6, 4},
		{"cross", `{"left":{"price":{}},"op":"crosses_above","right":{"field":"e.x"}}`, "condition.right", 100, 110},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := make(map[string]int)
			src := fieldHistory{fixedHistory(bars), func(symbol string, req map[string]engine.FieldRequest) (map[string]float64, error) {
				calls[symbol]++
				if len(req) != 1 || req[tc.path].Endpoint != "e" {
					t.Fatalf("unexpected requests: %+v", req)
				}
				value := tc.next
				if symbol == "A" && calls[symbol] == 1 {
					value = tc.first
				}
				return map[string]float64{tc.path: value}, nil
			}}
			svc := NewWithDaily(replayRule(tc.raw, "A", "B"), src)
			got, err := svc.Backtest(t.Context(), "u", "r", 3)
			if err != nil || len(got) != 2 || calls["A"] != 1 || calls["B"] != 1 {
				t.Fatalf("first replay %+v, calls %v, err %v", got, calls, err)
			}
			for i, day := range []int{1, 3} {
				if got[i].Date != bars[day].Date || got[i].Symbol != "A" || got[i].Values[tc.path] != tc.first {
					t.Fatal(got)
				}
			}
			got, err = svc.Backtest(t.Context(), "u", "r", 3)
			if err != nil || len(got) != 0 || calls["A"] != 2 || calls["B"] != 2 {
				t.Fatalf("second replay %+v, calls %v, err %v", got, calls, err)
			}
		})
	}
}

func TestReplayIgnoresLiveFields(t *testing.T) {
	const left, right = "condition.left", "condition.right"
	bars := sessions(99, 101)
	raw := strings.Replace(field, "gt", "crosses_above", 1)
	stored := replayRule(raw, "A")
	store := &scheduledStore{
		Store: stored,
		rules: []engine.ScheduledRule{{
			Rule: stored.rule, DailyDates: map[string]string{"A": bars[0].Date},
			DailyFields: map[string]map[string]float64{"A": {left: 1, right: 2}},
		}},
		saved: make(map[string][]engine.DailyCheck),
	}
	src := fieldHistory{fixedHistory(bars), func(string, map[string]engine.FieldRequest) (map[string]float64, error) {
		return map[string]float64{left: 3, right: 2}, nil
	}}
	svc := NewWithDaily(store, src)
	// Both fields are fixed in replay. The live pair still has to cross.
	if got, err := svc.Backtest(t.Context(), "u", "r", 1); err != nil || len(got) != 0 || len(store.saved) != 0 {
		t.Fatalf("replay used live state: %+v, %+v, %v", got, store.saved, err)
	}
	if err := svc.pollDaily(t.Context(), store, bars[1].ClosedAt); err != nil || len(store.saved["rA"]) != 1 || !store.saved["rA"][0].Matched {
		t.Fatalf("lost live crossing: %+v, %v", store.saved, err)
	}
}

func TestLiveFieldsCatchUp(t *testing.T) {
	const raw = `{"all":[
		{"left":{"price":{}},"op":"crosses_above","right":{"field":"e.limit"}},
		{"left":{"indicator":{"name":"sma","interval":"1day"}},"op":"crosses_above","right":{"field":"e.limit"}}
	]}`
	const priceLimit, smaLimit = "condition.all[0].right", "condition.all[1].right"
	const sma = "condition.all[1].left"
	bars := sessions(99, 101, 99, 102)
	for i := range bars {
		bars[i].Values = map[string]float64{sma: bars[i].Close + 0.5}
	}
	// Only B has a committed pair below the limit for both comparisons.
	// C lacks a saved snapshot, D has only pre-activation context.
	rule := engine.ScheduledRule{
		Rule: replayRule(raw, "A", "B", "C").rule, CreatedAt: bars[0].ClosedAt.Add(-time.Hour),
		DailyDates: map[string]string{"A": bars[0].Date, "B": bars[0].Date, "C": bars[0].Date},
		DailyFields: map[string]map[string]float64{
			"A": {priceLimit: 99, smaLimit: 99},
			"B": {priceLimit: 100, smaLimit: 100},
		},
	}
	fresh := engine.ScheduledRule{Rule: replayRule(raw, "D").rule, CreatedAt: bars[0].ClosedAt}
	fresh.ID = "fresh"
	store := &scheduledStore{rules: []engine.ScheduledRule{rule, fresh}, saved: make(map[string][]engine.DailyCheck)}
	calls := make(map[string]int)
	values := map[string]float64{priceLimit: 100, smaLimit: 100}
	src := fieldHistory{fixedHistory(bars), func(symbol string, req map[string]engine.FieldRequest) (map[string]float64, error) {
		calls[symbol]++
		if len(req) != 2 || req[priceLimit].Endpoint != "e" || req[smaLimit].Endpoint != "e" {
			t.Fatalf("field requests: %+v", req)
		}
		return values, nil
	}}
	svc := NewWithDaily(store, src)
	if err := svc.pollDaily(t.Context(), store, bars[0].ClosedAt); err != nil || len(calls) != 0 || len(store.saved) != 0 {
		t.Fatalf("field work before a new close: %v, %v, %v", calls, store.saved, err)
	}
	if err := svc.pollDaily(t.Context(), store, bars[3].ClosedAt); err != nil {
		t.Fatal(err)
	}
	for _, symbol := range []string{"A", "B", "C", "D"} {
		checks := store.saved["r"+symbol]
		if symbol == "D" {
			checks = store.saved["freshD"]
		}
		if calls[symbol] != 1 || len(checks) != 3 {
			t.Fatalf("%s: calls %v, checks %+v", symbol, calls, checks)
		}
		cursor := rule.DailyDates[symbol]
		for i, check := range checks {
			want := i == 2 || i == 0 && symbol == "B"
			if check.Date != bars[i+1].Date || check.Matched != want || check.PreviousDate != cursor || !maps.Equal(check.Fields, values) {
				t.Fatalf("%s day %d: %+v, want matched=%v previous=%q", symbol, i+1, check, want, cursor)
			}
			cursor = check.Date
		}
	}
	if !maps.Equal(values, map[string]float64{priceLimit: 100, smaLimit: 100}) || rule.DailyFields["A"][smaLimit] != 99 {
		t.Fatalf("mutated field input: %v, %v", values, rule.DailyFields)
	}
	for _, bar := range bars {
		if !maps.Equal(bar.Values, map[string]float64{sma: bar.Close + 0.5}) {
			t.Fatalf("mutated history: %+v", bar)
		}
	}
	values[priceLimit] = 110
	if store.saved["rB"][0].Fields[priceLimit] != 100 {
		t.Fatal("saved checks alias the source map")
	}
}

func TestFieldFailuresBlockWholeSymbol(t *testing.T) {
	raw := `{"any":[` + threshold + `,` + field + `]}`
	bars := sessions(101, 102)
	src := fieldHistory{fixedHistory(bars), func(symbol string, _ map[string]engine.FieldRequest) (map[string]float64, error) {
		if symbol == "B" {
			return map[string]float64{"condition.any[1].left": 2}, errors.New("private provider failure")
		}
		return nil, nil
	}}
	replay := NewWithDaily(replayRule(raw, "A", "B"), src)
	if got, err := replay.Backtest(t.Context(), "u", "r", 2); got != nil || err != engine.ErrUnavailable {
		t.Fatalf("partial results or leaked error: %v, %v", got, err)
	}
	store := &scheduledStore{
		rules: []engine.ScheduledRule{{Rule: replayRule(raw, "B", "A").rule}},
		saved: make(map[string][]engine.DailyCheck),
	}
	if err := NewWithDaily(store, src).pollDaily(t.Context(), store, bars[1].ClosedAt); err != engine.ErrUnavailable || len(store.saved["rB"]) != 0 {
		t.Fatalf("failure on B: %+v, %v", store.saved, err)
	}
	checks := store.saved["rA"]
	if len(checks) != 2 || !checks[0].Matched || checks[0].Fields == nil || len(checks[0].Fields) != 0 {
		t.Fatalf("A lost the confirmed empty snapshot: %+v", checks)
	}
	want := map[string]any{"condition.any[0].left": 101.0, "condition.any[0].right": 100.0,
		"condition.any[1].left": nil, "condition.any[1].right": nil}
	if !maps.Equal(checks[0].Values, want) {
		t.Fatal(checks[0].Values)
	}
}

// FLD-10: the provider owns rate limits. Simulate its failed fetch, then
// the next minute's poll, before making the following day's close eligible.
func TestFieldRetryUsesReplacementReport(t *testing.T) {
	const raw = `{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":6.5}}`
	const path = "condition.left"
	bars := sessions(101, 102)
	calls := 0
	src := fieldHistory{fixedHistory(bars), func(string, map[string]engine.FieldRequest) (map[string]float64, error) {
		calls++
		switch calls {
		case 1:
			return map[string]float64{path: 6.88}, errors.New("429")
		case 2:
			return map[string]float64{path: 6.06}, nil
		default:
			return map[string]float64{path: 6.7}, nil
		}
	}}
	store := &scheduledStore{rules: []engine.ScheduledRule{{Rule: replayRule(raw, "A").rule}}, saved: make(map[string][]engine.DailyCheck)}
	svc := NewWithDaily(store, src)
	if err := svc.pollDaily(t.Context(), store, bars[0].ClosedAt); err != engine.ErrUnavailable || calls != 1 || len(store.saved) != 0 {
		t.Fatalf("unexpected retry or advance: %v, %v, %v", calls, store.saved, err)
	}
	if err := svc.pollDaily(t.Context(), store, bars[0].ClosedAt.Add(time.Minute)); err != nil || len(store.saved["rA"]) != 1 {
		t.Fatalf("retry: %v, %v", store.saved, err)
	}
	first := store.saved["rA"][0]
	if first.Matched || first.Date != bars[0].Date || first.Fields[path] != 6.06 || first.PreviousDate != "" {
		t.Fatalf("incorrect first close: %+v", first)
	}
	store.rules[0].DailyDates = map[string]string{"A": first.Date}
	store.rules[0].DailyFields = map[string]map[string]float64{"A": first.Fields}
	if err := svc.pollDaily(t.Context(), store, bars[1].ClosedAt.Add(-time.Second)); err != nil || calls != 2 || len(store.saved["rA"]) != 1 {
		t.Fatalf("fetched between sessions: %v, %v, %v", calls, store.saved, err)
	}
	if err := svc.pollDaily(t.Context(), store, bars[1].ClosedAt); err != nil || calls != 3 || len(store.saved["rA"]) != 2 {
		t.Fatalf("second close: %v, %v, %v", calls, store.saved, err)
	}
	second := store.saved["rA"][1]
	if !second.Matched || !second.ClosedAt.Equal(bars[1].ClosedAt) || second.Values[path] != 6.7 || second.PreviousDate != first.Date {
		t.Fatalf("wrong firing: %+v", second)
	}
}
