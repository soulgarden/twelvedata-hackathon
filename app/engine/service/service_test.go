package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	threshold = `{"left":{"price":{}},"op":"gt","right":{"value":100}}`
	crossing  = `{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}`
	stream    = `{"left":{"price":{}},"op":"gt","right":{"indicator":{"name":"rsi","interval":"5min","time_period":14}}}`
	daily     = `{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`
	field     = `{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"field":"stats.rows.1.Line-item.Revenue (USD)"}}`
	news      = `{"news":{}}`
	constant  = `{"left":{"value":-1.5e-2},"op":"lt","right":{"value":0}}`
)

type ruleStore struct {
	engine.Store
	user  string
	rule  engine.Rule
	since *time.Time
}

func (s *ruleStore) Create(_ context.Context, user string, rule engine.Rule) (string, error) {
	s.user, s.rule = user, rule
	return "created", nil
}

func (s *ruleStore) Get(_ context.Context, user, id string) (engine.Rule, error) {
	if s.user != user || s.rule.ID != id {
		return engine.Rule{}, engine.ErrNotFound
	}
	return s.rule, nil
}

func (s *ruleStore) Alerts(_ context.Context, user string, since *time.Time) ([]engine.Alert, error) {
	s.user, s.since = user, since
	return nil, nil
}

func assertInvalid(t *testing.T, err error, paths ...string) {
	t.Helper()
	if !errors.Is(err, engine.ErrInvalid) {
		t.Fatalf("expected invalid request, got %v", err)
	}
	for _, path := range paths {
		if !strings.Contains(err.Error(), path) {
			t.Errorf("missing %q in %v", path, err)
		}
	}
}

func indicator(params string) string {
	return `{"left":{"price":{}},"op":"gt","right":{"indicator":{` + params + `}}}`
}

func TestCreatePreservesRule(t *testing.T) {
	deep := crossing
	for range 24 {
		deep = `{"any":[{"all":[` + deep + `]}]}`
	}
	for _, cond := range []string{
		threshold, crossing, deep, daily, stream, field, news,
		`{"all":[` + constant + `,` + threshold + `]}`,
		`{"any":[` + field + `,` + daily + `,` + threshold + `]}`,
		indicator(`"name":"sma","interval":"1day","time_period":1.0`),
		indicator(`"name":"sma","interval":"1min","time_period":3e0`),
		indicator(`"name":"sma","interval":"1day","time_period":8.00e2`),
		indicator(`"name":"t3ma","interval":"1day","v_factor":0.99999999999999999`),
		indicator(`"name":"t3ma","interval":"1day","v_factor":10E-1`),
		indicator(`"name":"t3ma","interval":"1day","v_factor":-0.00e1000000`),
		indicator(`"name":"dpo","interval":"1day","centered":true,"series_type":"close"`),
		indicator(`"name":"macd","interval":"1h","output":"macd_signal","fast_period":3,"slow_period":7,"signal_period":3`),
		indicator(`"name":"bbands","interval":"1min","output":"middle_band","sd":0.5,"ma_type":"SMA"`),
		indicator(`"name":"maxindex","interval":"1day","output":"maxidx"`),
		indicator(`"name":"stochrsi","interval":"1day","output":"d"`),
		indicator(`"name":"vwap","interval":"1day","output":"vwap_lower","sd":2,"sd_time_period":9`),
	} {
		store := new(ruleStore)
		rule := engine.Rule{Symbols: []string{"AAPL", "EUR/USD"}, Condition: json.RawMessage(cond)}
		id, err := New(store).Create(t.Context(), "user", rule)
		if err != nil || id != "created" || store.user != "user" || !reflect.DeepEqual(store.rule, rule) || string(store.rule.Condition) != cond {
			t.Errorf("create %s: id %q, err %v, stored %+v", cond, id, err, store.rule)
		}
	}
}

func TestInvalidConditionPaths(t *testing.T) {
	cases := []struct{ cond, path string }{
		{`null`, "condition"},
		{threshold + ` {}`, "condition"},
		{threshold + `]`, "condition"},
		{threshold[:len(threshold)-1], "condition"},
		{strings.Replace(threshold, "100", "1e999999", 1), "condition.right.value"},
		{strings.Replace(threshold, "100", "1e-999999", 1), "condition.right.value"},
		{indicator(`"name":"sma","interval":"1day","extension":[{"x":1e999999}]`), "condition.right.indicator.extension"},
		{indicator(`"name":"sma","interval":"1day","time_period":0.99999999999999999`), "condition.right.indicator.time_period"},
		{indicator(`"name":"sma","interval":"1min","time_period":3.00000000000000001`), "condition.right.indicator.time_period"},
		{indicator(`"name":"sma","interval":"1day","time_period":800.00000000000001`), "condition.right.indicator.time_period"},
		{indicator(`"name":"t3ma","interval":"1day","v_factor":1.00000000000000001`), "condition.right.indicator.v_factor"},
		{`{}`, "condition"},
		{`{"any":[]}`, "condition.any"},
		{`{"all":false}`, "condition.all"},
		{`{"all":[null]}`, "condition.all[0]"},
		{`{"all":[` + threshold + `],"any":[]}`, "condition.all"},
		{`{"any":[` + threshold + `],"op":"lt"}`, "condition.any"},
		{`{"news":{"filter":1}}`, "condition.news"},
		{`{"news":null}`, "condition.news"},
		{`{"any":[` + threshold + `,` + news + `]}`, "condition.any[1].news"},
		{`{"left":{"price":{}},"op":"lt"}`, "condition.right"},
		{`{"right":{"value":1},"op":"lt"}`, "condition.left"},
		{`{"left":{"price":{}},"right":{"value":1}}`, "condition.op"},
		{`{"left":{"price":{}},"op":"lt","right":{"value":1},"extra":1}`, "condition.extra"},
		{`{"any":[` + threshold + `,{"all":[` + strings.Replace(threshold, "gt", "between", 1) + `]}]}`, "condition.any[1].all[0].op"},
		{strings.Replace(threshold, "price", "vibes", 1), "condition.left.vibes"},
		{strings.Replace(threshold, `"price":{}`, `"price":null`, 1), "condition.left.price"},
		{strings.Replace(threshold, `"price":{}`, `"price":{"extra":0}`, 1), "condition.left.price"},
		{strings.Replace(threshold, `"price":{}`, `"price":{},"value":1`, 1), "condition.left"},
		{strings.Replace(threshold, "100", `"100"`, 1), "condition.right.value"},
		{strings.Replace(threshold, "100", "false", 1), "condition.right.value"},
		{`{"all":[` + constant + `,` + constant + `]}`, "condition"},
	}
	for _, bad := range []string{"earnings", "foo..x", "foo. ", "foo.-1", "foo.01", "foo.+1", "/x.path", "x?y.path", "API_usage.x", "batch.x", "Complex.x"} {
		cases = append(cases, struct{ cond, path string }{strings.Replace(field, "earnings.earnings.0.surprise_prc", bad, 1), "condition.left.field"})
	}
	for _, tc := range cases {
		store := new(ruleStore)
		_, err := New(store).Create(t.Context(), "user", engine.Rule{Symbols: []string{"A"}, Condition: []byte(tc.cond)})
		assertInvalid(t, err, tc.path)
		if store.user != "" {
			t.Fatalf("invalid definition reached store: %s", tc.cond)
		}
	}
}

func TestIndicatorValidation(t *testing.T) {
	for _, tc := range []struct{ params, key string }{
		{`"interval":"1day"`, "name"},
		{`"name":"rsi"`, "interval"},
		{`"name":"rsi?key","interval":"1day"`, "name"},
		{`"name":"custom","interval":"1day"`, "name"},
		{`"name":"RSI","interval":"1day"`, "name"},
		{`"name":"sma","interval":"1day","sd":2`, "sd"},
		{`"name":"sma","interval":"1min","time_peroid":2`, "time_peroid"},
		{`"name":"sma","interval":"1min","slow_period":2`, "slow_period"},
		{`"name":"ad","interval":"1day","series_type":"close"`, "series_type"},
		{`"name":"macd","interval":"1day","time_period":2`, "time_period"},
		{`"name":"maxindex","interval":"1day","output":"maxindex"`, "output"},
		{`"name":"vwap","interval":"1day","sd":2`, "sd_time_period"},
		{`"name":"vwap","interval":"1day","sd_time_period":2`, "sd"},
		{`"name":"rsi","interval":"13min"`, "interval"},
		{`"name":"atr","interval":"1h"`, "name"},
		{`"name":"roc","interval":"1h","time_period":0`, "time_period"},
		{`"name":"rsi","interval":"1day","time_period":1.5`, "time_period"},
		{`"name":"ema","interval":"1day","time_period":801`, "time_period"},
		{`"name":"sma","interval":"1h","series_type":"volume"`, "series_type"},
		{`"name":"macd","interval":"1min","slow_period":-1`, "slow_period"},
		{`"name":"macd","interval":"1day","signal_period":"9"`, "signal_period"},
		{`"name":"bbands","interval":"5min","sd":0`, "sd"},
		{`"name":"bbands","interval":"5min","ma_type":"bad"`, "ma_type"},
		{`"name":"bbands","interval":"1day","output":"upper"`, "output"},
		{`"name":"rsi","interval":"1min","output":"bogus"`, "output"},
		{`"name":"rsi","interval":"1day","output":null`, "output"},
		{`"name":"vwap","interval":"1day","output":"vwap_upper"`, "output"},
	} {
		_, err := compile([]byte(indicator(tc.params)))
		assertInvalid(t, err, "condition.right.indicator."+tc.key)
	}
	_, err := compile([]byte(indicator(`"name":"macd","interval":"1day","output":"signal"`)))
	assertInvalid(t, err, "condition.right.indicator.output", `"signal"`, "macd_signal", "macd_hist")
}

func TestClockAndSymbols(t *testing.T) {
	s := New(new(ruleStore))
	for _, dailyInput := range []string{daily, field} {
		raw := `{"any":[` + threshold + `,{"all":[` + stream + `,` + dailyInput + `]}]}`
		_, err := compile([]byte(raw))
		assertInvalid(t, err, "condition.any[1].all[0].right.indicator.interval", "condition.any[1].all[1].left")
	}
	for _, symbols := range [][]string{nil, {""}, {" \t"}, {"EVAL:  "}, {"EUR/USD", "EUR/USD"}} {
		_, err := s.Create(t.Context(), "u", engine.Rule{Symbols: symbols, Condition: []byte(threshold)})
		assertInvalid(t, err, "symbols")
	}
	for _, cond := range []string{daily, field, news, threshold, stream} {
		_, err := s.Create(t.Context(), "u", engine.Rule{Symbols: []string{"A", "EVAL:A"}, Condition: []byte(cond)})
		if cond == threshold || cond == stream {
			if err != nil {
				t.Error(err)
			}
		} else {
			assertInvalid(t, err, "symbols[1]", "EVAL:A")
		}
	}
}

func TestBacktestDaysRange(t *testing.T) {
	var requested []int
	s := NewWithDaily(replayRule(threshold, "A"), historyFunc(func(_ context.Context, _ string, days int, _ map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
		requested = append(requested, days)
		return sessions(101), nil
	}))
	for _, days := range []int{0, -1, 4997, 5000} {
		_, err := s.Backtest(t.Context(), "u", "r", days)
		assertInvalid(t, err, "days", "1 and 4996")
	}
	if len(requested) != 0 {
		t.Fatalf("invalid days reached history source: %v", requested)
	}
	for _, days := range []int{1, 4996} {
		if _, err := s.Backtest(t.Context(), "u", "r", days); err != nil {
			t.Fatalf("days=%d: %v", days, err)
		}
	}
	if !reflect.DeepEqual(requested, []int{1, 4996}) {
		t.Fatalf("history requests: %v", requested)
	}
}

func TestBacktestEligibility(t *testing.T) {
	store := &ruleStore{user: "u", rule: engine.Rule{ID: "r", Symbols: []string{"A"}}}
	s := New(store)
	if _, err := s.Backtest(t.Context(), "other", "r", 30); !errors.Is(err, engine.ErrNotFound) {
		t.Fatal(err)
	}
	for _, cond := range []string{daily, threshold, field} {
		store.rule.Condition = []byte(cond)
		if _, err := s.Backtest(t.Context(), "u", "r", 30); !errors.Is(err, engine.ErrUnavailable) {
			t.Fatalf("missing daily data: %v", err)
		}
	}
	store.rule.Condition = []byte(news)
	_, err := s.Backtest(t.Context(), "u", "r", 1)
	assertInvalid(t, err, "condition.news")
	store.rule.Condition = []byte(stream)
	_, err = s.Backtest(t.Context(), "u", "r", 1)
	assertInvalid(t, err, "condition.right.indicator.interval")
	store.rule.Condition = []byte(threshold)
	store.rule.Symbols = []string{"A", "EVAL:A"}
	_, err = s.Backtest(t.Context(), "u", "r", 30)
	assertInvalid(t, err, "symbols[1]")
}

func TestSinceRoundsUpToDatabasePrecision(t *testing.T) {
	store := new(ruleStore)
	s := New(store)
	for input, want := range map[string]string{
		"2026-12-12T13:02:03.12345600000+01:00": "2026-12-12T12:02:03.123456Z",
		"2026-12-12T11:02:03.12345600001-01:00": "2026-12-12T12:02:03.123457Z",
		"2026-12-12T12:02:03.1234569Z":          "2026-12-12T12:02:03.123457Z",
		"2026-12-31T23:59:59.99999999999Z":      "2027-01-01T00:00:00Z",
	} {
		_, err := s.Alerts(t.Context(), "u", input)
		if err != nil || store.user != "u" || store.since == nil || store.since.Format(time.RFC3339Nano) != want {
			t.Errorf("%s: got %v, err %v", input, store.since, err)
		}
	}
	if _, err := s.Alerts(t.Context(), "u", ""); err != nil || store.since != nil {
		t.Fatalf("omitted since: %v, %v", err, store.since)
	}
	for _, input := range []string{"2026-02-29T00:00:00Z", "2026-01-02", "2026-01-02T03:04:05", "2026-01-02T03:04:05+24:00", "2026-01-02T03:04:05-01:60", "2026-01-02T03:04:05,1Z"} {
		_, err := s.Alerts(t.Context(), "u", input)
		assertInvalid(t, err, "since")
	}
}

func TestParameterNamesAndProviderControls(t *testing.T) {
	for _, key := range []string{"Name", "InterVal", "Output", "Time_Period", "APIkey", "api_key", "Symbol", "dp", "Format", "order", "start_date", "timeZone", "OutputSize", "include_ohlc"} {
		raw := indicator(`"name":"sma","interval":"1day","` + key + `":"do-not-reflect-this-value"`)
		_, err := compile([]byte(raw))
		assertInvalid(t, err, "condition.right.indicator."+key)
		if strings.Contains(err.Error(), "do-not-reflect-this-value") {
			t.Fatal("the rejected parameter value was reflected")
		}
	}
	for _, key := range []string{"Left", "OP", "Right"} {
		_, err := compile([]byte(strings.Replace(threshold, strings.ToLower(key), key, 1)))
		assertInvalid(t, err, "condition."+key)
	}
	for _, params := range []string{
		`"name":"tema","interval":"1day","time_period":801`,
		`"name":"macd","interval":"1min","signal_period":801`,
		`"name":"ema","interval":"1h","time_period":800`,
	} {
		if _, err := compile([]byte(indicator(params))); err != nil {
			t.Error(err)
		}
	}
}

func TestTypedParametersAtServiceBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
	}{
		{"bbands", "series_type", "false"}, {"sma", "series_type", "[]"},
		{"ma", "ma_type", "{}"}, {"ma", "ma_type", "12"},
		{"bbands", "sd", `"1"`}, {"bbands", "sd", "null"}, {"dpo", "centered", `"true"`},
		{"keltner", "multiplier", "1.5"}, {"supertrend", "multiplier", "1.00000000000000001"},
		{"macd", "signal_period", "9007199254740992.1"},
		{"sma", "time_period", "3." + strings.Repeat("0", 20000) + "1"}, {"t3ma", "v_factor", "-1e-999999"},
		{"ema", "time_period", "0e1000000"}, {"t3ma", "v_factor", "1e999999"},
		{"sma", "time_period", "[2]"}, {"macd", "signal_period", "false"},
		{"t3ma", "v_factor", "1.01"}, {"sar", "acceleration", `"0.2"`},
	} {
		params := `"name":"` + tc.name + `","interval":"1day","` + tc.key + `":` + tc.value
		_, err := compile([]byte(indicator(params)))
		assertInvalid(t, err, "condition.right.indicator."+tc.key)
	}
	for _, params := range []string{
		`"name":"sma","interval":"1day","series_type":"volume","time_period":1`,
		`"name":"dpo","interval":"1day","centered":false`,
		`"name":"t3ma","interval":"1day","v_factor":0`,
		`"name":"bbands","interval":"5min","sd":0.5,"ma_type":"EMA"`,
	} {
		if _, err := compile([]byte(indicator(params))); err != nil {
			t.Error(err)
		}
	}
}

func TestLongIndicatorPeriods(t *testing.T) {
	const params = `"name":"sma","interval":"1day","time_period":0.`
	for _, tc := range []struct {
		zeros  int
		suffix string
		valid  bool
	}{
		{9999, "1e100000", false},                   // 10^90000
		{99999, "1e100000", true},                   // 1
		{99999, "100000000000000001e100000", false}, // 1.00000000000000001
	} {
		raw := indicator(params + strings.Repeat("0", tc.zeros) + tc.suffix)
		_, err := compile([]byte(raw))
		if !tc.valid {
			assertInvalid(t, err, "condition.right.indicator.time_period")
		} else if err != nil {
			t.Error(err)
		}
	}
}

func TestSymbolValidationPaths(t *testing.T) {
	assertInvalid(t, validateSymbols([]string{"A", "B", "C", "B"}), "symbols[3]: duplicate of symbols[1]")
	for _, bad := range []string{"", " ", "EVAL:\t", " AAPL", "AAPL\u00a0", " EVAL:A", "EVAL:A ", "eval:A", "Eval:A", "eVaL:A"} {
		_, err := New(new(ruleStore)).Create(t.Context(), "u", engine.Rule{Symbols: []string{"A", bad}, Condition: []byte(threshold)})
		assertInvalid(t, err, "symbols[1]")
	}
}
