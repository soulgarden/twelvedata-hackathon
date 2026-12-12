package repository

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	pathLeft  = "condition.all[0].left"
	pathRight = "condition.all[0].right"
)

func rsiRequest() map[string]engine.IndicatorRequest {
	return map[string]engine.IndicatorRequest{
		pathLeft: {Name: "rsi", Output: "rsi", Params: map[string]any{"time_period": json.Number("14")}},
	}
}

func TestHistoryStockAfterFridayClose(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 14)))
	f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", lineRows(datesOf(aaplRows), "rsi", anyStrings(aaplRSI))))

	bars, err := f.daily.History(context.Background(), "AAPL", 3, rsiRequest())
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 4 || bars[0].Date != "2026-12-08" || bars[3].Date != "2026-12-11" {
		t.Fatalf("bars = %+v", bars)
	}
	last := bars[3]
	if last.Close != 338.64999 || last.Values[pathLeft] != 40.60667 {
		t.Fatalf("last = %+v", last)
	}
	if want := mustTime(t, "2026-12-11T21:00:00Z"); !last.ClosedAt.Equal(want) || last.ClosedAt.Location() != time.UTC {
		t.Fatalf("closedAt = %v, want %v UTC", last.ClosedAt, want)
	}
	checkQuery(t, f.provider, "time_series", map[string]string{
		"symbol": "AAPL", "interval": "1day", "outputsize": "20", "format": "JSON", "order": "desc",
	})
	checkQuery(t, f.provider, "rsi", map[string]string{"outputsize": "7", "time_period": "14", "interval": "1day"})
	if takes, _ := f.budget.counts(); takes != 2 || f.provider.total() != 2 {
		t.Fatalf("credits = %d, calls = %d, want 2 each", takes, f.provider.total())
	}
}

func checkQuery(t *testing.T, p *provider, endpoint string, want map[string]string) {
	t.Helper()
	got := p.query(endpoint)
	for key, value := range want {
		if got.Get(key) != value {
			t.Errorf("/%s %s = %q, want %q", endpoint, key, got.Get(key), value)
		}
	}
	for _, key := range []string{"output", "name", "apikey", "timezone", "start_date"} {
		if got.Has(key) {
			t.Errorf("/%s must not send %s", endpoint, key)
		}
	}
}

func TestHistorySessionCalendars(t *testing.T) {
	week := [][2]string{{"2026-12-07", "1"}, {"2026-12-08", "2"}, {"2026-12-09", "3"}, {"2026-12-10", "4"}, {"2026-12-11", "5"}}
	july := [][2]string{{"2026-07-06", "1"}, {"2026-07-07", "2"}, {"2026-07-08", "3"}, {"2026-07-09", "4"}, {"2026-07-10", "5"}}
	cryptoDays := [][2]string{{"2026-12-08", "1"}, {"2026-12-09", "2"}, {"2026-12-10", "3"}, {"2026-12-11", "4"}, {"2026-12-12", "5"}}
	cases := []struct {
		name, symbol, zone, kind, now string
		rows                          [][2]string
		wantFirst, wantLast, closeAt  string
	}{
		{"new york before settle", "AAPL", nyZone, "Common Stock", "2026-12-11T21:10:00Z", week, "2026-12-08", "2026-12-10", "2026-12-10T21:00:00Z"},
		{"new york during session", "AAPL", nyZone, "Common Stock", "2026-12-11T18:00:00Z", week, "2026-12-08", "2026-12-10", "2026-12-10T21:00:00Z"},
		{"new york summer time", "AAPL", nyZone, "Common Stock", "2026-07-10T20:16:00Z", july, "2026-07-08", "2026-07-10", "2026-07-10T20:00:00Z"},
		{"etf friday without next row", "SPY", nyZone, "ETF", "2026-12-12T09:00:00Z", week, "2026-12-09", "2026-12-11", "2026-12-11T21:00:00Z"},
		{"tokyo", "7203", "Asia/Tokyo", "Common Stock", "2026-12-11T06:50:00Z", week, "2026-12-09", "2026-12-11", "2026-12-11T06:30:00Z"},
		{"tokyo before settle", "7203", "Asia/Tokyo", "Common Stock", "2026-12-11T06:40:00Z", week, "2026-12-08", "2026-12-10", "2026-12-10T06:30:00Z"},
		{"london summer time", "VOD", "Europe/London", "Common Stock", "2026-07-10T15:50:00Z", july, "2026-07-08", "2026-07-10", "2026-07-10T15:30:00Z"},
		{"unknown exchange replay after settle", "INFY", "Asia/Kolkata", "Common Stock", "2026-12-11T18:50:00Z", week, "2026-12-09", "2026-12-11", ""},
		{"unknown exchange before midnight", "INFY", "Asia/Kolkata", "Common Stock", "2026-12-11T18:20:00Z", week, "2026-12-08", "2026-12-10", ""},
		{"unknown venue in known zone", "OTHER", nyZone, "Common Stock", "2026-12-11T22:00:00Z", week, "2026-12-08", "2026-12-10", ""},
		{"crypto final without next row", "BTC/USD", "UTC", "Digital Currency", "2026-12-12T00:02:00Z", cryptoDays[:4], "2026-12-09", "2026-12-11", "2026-12-12T00:00:00Z"},
		{"stock final at boundary without next row", "AAPL", nyZone, "Common Stock", "2026-12-11T21:15:00Z", week, "2026-12-09", "2026-12-11", "2026-12-11T21:00:00Z"},
		{"crypto excludes current utc date", "BTC/USD", "UTC", "Digital Currency", "2026-12-12T10:00:00Z", cryptoDays, "2026-12-09", "2026-12-11", "2026-12-12T00:00:00Z"},
		{"crypto right after midnight", "BTC/USD", "UTC", "Digital Currency", "2026-12-12T00:01:00Z", cryptoDays, "2026-12-08", "2026-12-10", "2026-12-11T00:00:00Z"},
		{"forex without zone uses utc", "EUR/USD", "", "Physical Currency", "2026-12-12T10:00:00Z", cryptoDays, "2026-12-09", "2026-12-11", "2026-12-12T00:00:00Z"},
	}
	mics := map[string]string{"AAPL": "XNGS", "SPY": "ARCX", "7203": "XTKS", "VOD": "XLON", "OTHER": "XXXX"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.now)
			m := map[string]any{"symbol": tc.symbol, "interval": "1day", "type": tc.kind, "mic_code": mics[tc.symbol]}
			if tc.zone != "" {
				m["exchange_timezone"] = tc.zone
			}
			f.provider.set("time_series", seriesBody(t, m, tc.rows))
			bars, err := f.daily.History(context.Background(), tc.symbol, 2, nil)
			if err != nil {
				t.Fatal(err)
			}
			last := bars[len(bars)-1]
			if len(bars) != 3 || bars[0].Date != tc.wantFirst || last.Date != tc.wantLast {
				t.Fatalf("dates = %+v", bars)
			}
			if tc.closeAt == "" {
				for _, bar := range bars {
					if !bar.ClosedAt.IsZero() {
						t.Fatalf("invented a session close for %s: %v", bar.Date, bar.ClosedAt)
					}
				}
			} else if !last.ClosedAt.Equal(mustTime(t, tc.closeAt)) {
				t.Fatalf("closedAt = %v, want %s", last.ClosedAt, tc.closeAt)
			}
		})
	}
}

func TestHistoryMergesLinesAndMapsParams(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	dates := datesOf(aaplRows)
	f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 32)))
	macd := make([]map[string]any, len(dates))
	for i, d := range dates {
		macd[i] = map[string]any{"datetime": d, "macd": "1.5", "macd_signal": "0.5", "macd_hist": "-0.25"}
	}
	f.provider.set("macd", indicatorBody(t, stockMeta, "MACD", macd))
	f.provider.set("bbands", indicatorBody(t, stockMeta, "BBANDS", lineRows(dates, "upper_band", anyStrings(aaplRSI))))
	params := map[string]any{"fast_period": json.Number("12"), "slow_period": 26, "signal_period": 9.0}
	requests := map[string]engine.IndicatorRequest{
		pathLeft:                {Name: "macd", Output: "macd", Params: params},
		pathRight:               {Name: "macd", Output: "macd_signal", Params: params},
		"condition.any[1].left": {Name: "macd", Output: "macd_hist", Params: params},
		"condition.any[2].left": {Name: "bbands", Output: "upper_band", Params: map[string]any{"sd": 2.5, "ma_type": "EMA", "time_period": int64(20)}},
	}
	bars, err := f.daily.History(context.Background(), "AAPL", 3, requests)
	if err != nil {
		t.Fatal(err)
	}
	if f.provider.hit("macd") != 1 || f.provider.hit("bbands") != 1 {
		t.Fatalf("macd calls = %d, bbands calls = %d, want 1 each", f.provider.hit("macd"), f.provider.hit("bbands"))
	}
	got := bars[3].Values
	if got[pathLeft] != 1.5 || got[pathRight] != 0.5 || got["condition.any[1].left"] != -0.25 || got["condition.any[2].left"] != 40.60667 {
		t.Fatalf("values = %v", got)
	}
	checkQuery(t, f.provider, "macd", map[string]string{"fast_period": "12", "slow_period": "26", "signal_period": "9"})
	checkQuery(t, f.provider, "bbands", map[string]string{"sd": "2.5", "ma_type": "EMA", "time_period": "20"})
}

func TestIndicatorRequestKey(t *testing.T) {
	build := func(size int, params map[string]any) request {
		t.Helper()
		req, err := indicatorRequest(pathLeft, "BTC/USD", size, engine.IndicatorRequest{
			Name: "bbands", Output: "upper_band", Params: params,
		})
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	params := map[string]any{"time_period": 20, "ma_type": "SMA"}
	req := build(7, params)
	const want = "bbands?format=JSON&interval=1day&ma_type=SMA&order=desc&outputsize=7&symbol=BTC%2FUSD&time_period=20"
	if req.key != want {
		t.Fatalf("key = %q, want %q", req.key, want)
	}
	reordered := build(7, map[string]any{"ma_type": "SMA", "time_period": 20})
	if reordered.key != req.key {
		t.Errorf("parameter order changed key to %q", reordered.key)
	}
	for _, other := range []request{
		build(8, params),
		build(7, map[string]any{"time_period": 21, "ma_type": "SMA"}),
	} {
		if other.key == req.key || other.resource() != req.resource() {
			t.Errorf("expected distinct keys for the same resource: %q, %q", req.key, other.key)
		}
	}
}

func TestRequestKeyMatchesHTTP(t *testing.T) {
	req, err := indicatorRequest(pathLeft, "EUR/USD", 7, rsiRequest()[pathLeft])
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/"+req.key {
			t.Errorf("request URI = %q, want /%s", r.RequestURI, req.key)
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	d := NewDaily(server.URL+"/", testKey, server.Client(), &fakeBudget{})
	defer d.Close()
	if _, err := d.load(t.Context(), req, func(time.Time) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.cache.entries[req.key]; !ok {
		t.Errorf("response missing under %q", req.key)
	}
}

func TestHistoryRejectsUnsafeRequests(t *testing.T) {
	cases := map[string]engine.IndicatorRequest{
		"reserved apikey":     {Name: "rsi", Output: "rsi", Params: map[string]any{"apikey": "x"}},
		"reserved symbol":     {Name: "rsi", Output: "rsi", Params: map[string]any{"symbol": "MSFT"}},
		"reserved dates":      {Name: "rsi", Output: "rsi", Params: map[string]any{"start_date": "2020-01-01"}},
		"reserved size":       {Name: "rsi", Output: "rsi", Params: map[string]any{"outputsize": 5000}},
		"reserved zone":       {Name: "rsi", Output: "rsi", Params: map[string]any{"timezone": "UTC"}},
		"reserved format":     {Name: "rsi", Output: "rsi", Params: map[string]any{"format": "CSV"}},
		"reserved interval":   {Name: "rsi", Output: "rsi", Params: map[string]any{"interval": "1min"}},
		"case variant":        {Name: "rsi", Output: "rsi", Params: map[string]any{"Symbol": "MSFT"}},
		"nan":                 {Name: "rsi", Output: "rsi", Params: map[string]any{"time_period": math.NaN()}},
		"invalid json number": {Name: "rsi", Output: "rsi", Params: map[string]any{"time_period": json.Number("1e")}},
		"object value":        {Name: "rsi", Output: "rsi", Params: map[string]any{"time_period": map[string]any{}}},
		"null value":          {Name: "rsi", Output: "rsi", Params: map[string]any{"time_period": nil}},
		"control characters":  {Name: "rsi", Output: "rsi", Params: map[string]any{"ma_type": "SMA\n"}},
		"path traversal":      {Name: "../quote", Output: "rsi"},
		"uppercase name":      {Name: "RSI", Output: "rsi"},
		"time series":         {Name: "time_series", Output: "close"},
		"missing output":      {Name: "rsi"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			_, err := f.daily.History(context.Background(), "AAPL", 3, map[string]engine.IndicatorRequest{pathLeft: req})
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("err = %v, want ErrInvalidRequest", err)
			}
			if takes, _ := f.budget.counts(); takes != 0 || f.provider.total() != 0 {
				t.Fatalf("unsafe request spent %d credits and %d calls", takes, f.provider.total())
			}
		})
	}
	for _, days := range []int{0, -1, 4997, math.MaxInt - 1, math.MaxInt} {
		f := newFixture(t, "2026-12-11T21:20:00Z")
		if _, err := f.daily.History(context.Background(), "AAPL", days, nil); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("days %d: err = %v", days, err)
		}
	}
	for _, symbol := range []string{"", "AA PL", "AAPL\r\n", strings.Repeat("A", 65)} {
		f := newFixture(t, "2026-12-11T21:20:00Z")
		if _, err := f.daily.History(context.Background(), symbol, 3, nil); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("symbol %q: err = %v", symbol, err)
		}
	}
}

func TestHistorySlashSymbolIsEncoded(t *testing.T) {
	f := newFixture(t, "2026-12-12T10:00:00Z")
	rows := [][2]string{{"2026-12-08", "47328.08"}, {"2026-12-09", "50433.05"}, {"2026-12-10", "46920.25"}, {"2026-12-11", "46962.88"}, {"2026-12-12", "47000"}}
	f.provider.set("time_series", seriesBody(t, cryptoMeta, rows))
	bars, err := f.daily.History(context.Background(), "BTC/USD", 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bars[2].Close != 46962.88 || f.provider.query("time_series").Get("symbol") != "BTC/USD" {
		t.Fatalf("bars = %+v", bars)
	}
}

func TestHistoryUndefinedIndicatorValues(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	values := []any{"1", "1e400", nil, json.RawMessage("null"), "", "0"}
	rows := lineRows(datesOf(aaplRows), "chikou_span", values)
	f.provider.set("ichimoku", indicatorBody(t, stockMeta, "ICHIMOKU", rows))
	req := map[string]engine.IndicatorRequest{pathLeft: {Name: "ichimoku", Output: "chikou_span"}}
	bars, err := f.daily.History(context.Background(), "AAPL", 4, req)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, false, false, false, true} {
		if _, ok := bars[i].Values[pathLeft]; ok != want {
			t.Fatalf("bar %s defined = %v, want %v", bars[i].Date, ok, want)
		}
	}
	if v, ok := bars[4].Values[pathLeft]; !ok || v != 0 {
		t.Fatalf("a genuine zero must be kept, got %v %v", v, ok)
	}
}

func TestHistoryShortListing(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	rows := aaplRows[2:]
	f.provider.set("earliest_timestamp", `{"datetime":"2026-12-08 00:00:00"}`)
	f.provider.set("time_series", seriesBody(t, stockMeta, rows))
	sma := lineRows(datesOf(rows)[1:], "sma", []any{"0.00000", "0", "352.1"})
	f.provider.set("sma", indicatorBody(t, stockMeta, "SMA", sma))
	req := map[string]engine.IndicatorRequest{pathLeft: {Name: "sma", Output: "sma", Params: map[string]any{"time_period": 4}}}
	bars, err := f.daily.History(context.Background(), "AAPL", 3, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 4 {
		t.Fatalf("bars = %+v", bars)
	}
	for i, want := range []bool{false, false, false, true} {
		if _, ok := bars[i].Values[pathLeft]; ok != want {
			t.Fatalf("bar %s defined = %v, want %v", bars[i].Date, ok, want)
		}
	}
}

func TestHistoryRejectsInconsistentData(t *testing.T) {
	dates := datesOf(aaplRows)
	rsi := func(rows []map[string]any) string { return indicatorBody(t, stockMeta, "RSI", rows) }
	full := lineRows(dates, "rsi", anyStrings(aaplRSI))
	otherZone := map[string]any{"symbol": "AAPL", "interval": "1day", "exchange_timezone": "UTC", "indicator": map[string]any{}}
	cases := []struct {
		name, series, indicator string
		want                    error
	}{
		{"another symbol", seriesBody(t, map[string]any{"symbol": "MSFT", "interval": "1day", "exchange_timezone": nyZone}, aaplRows), "", ErrInconsistent},
		{"another interval", seriesBody(t, map[string]any{"symbol": "AAPL", "interval": "1week", "exchange_timezone": nyZone}, aaplRows), "", ErrInconsistent},
		{"missing zone", seriesBody(t, map[string]any{"symbol": "AAPL", "interval": "1day"}, aaplRows), "", ErrInconsistent},
		{"duplicate date", seriesBody(t, stockMeta, append([][2]string{{"2026-12-04", "1"}}, aaplRows...)), "", ErrInconsistent},
		{"unordered dates", seriesBody(t, stockMeta, [][2]string{aaplRows[1], aaplRows[0], aaplRows[2], aaplRows[3], aaplRows[4], aaplRows[5]}), "", ErrInconsistent},
		{"future date", seriesBody(t, stockMeta, append(aaplRows[1:], [2]string{"2026-12-14", "1"})), "", ErrInconsistent},
		{"intraday datetime", seriesBody(t, stockMeta, append(aaplRows[:5:5], [2]string{"2026-12-11 15:30:00", "1"})), "", ErrInconsistent},
		{"nonnumeric close", seriesBody(t, stockMeta, append(aaplRows[:5:5], [2]string{"2026-12-11", "n/a"})), "", ErrInconsistent},
		{"empty close", seriesBody(t, stockMeta, append(aaplRows[:5:5], [2]string{"2026-12-11", ""})), "", ErrInconsistent},
		{"empty values", render(t, stockMeta, []map[string]any{}), "", ErrInconsistent},
		{"malformed json", `{"meta":`, "", ErrUnavailable},
		{"duplicate indicator date", "", rsi(append(full[:3:3], full[2:]...)), ErrInconsistent},
		{"indicator gap", "", rsi(append(full[:3:3], full[4:]...)), ErrInconsistent},
		{"indicator extra date", seriesBody(t, stockMeta, earlierSessions(t, append(aaplRows[:3:3], aaplRows[4:]...), 14)), "", ErrInconsistent},
		{"indicator nonnumeric", "", rsi(lineRows(dates, "rsi", []any{"1", "2", "3", "4", "5", "high"})), ErrInconsistent},
		{"indicator for another symbol", "", indicatorBody(t, map[string]any{"symbol": "MSFT", "interval": "1day"}, "RSI", full), ErrInconsistent},
		{"indicator in another zone", "", render(t, otherZone, full), ErrInconsistent},
		{"endpoint is not an indicator", "", render(t, stockMeta, full), ErrRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			series, indicator := tc.series, tc.indicator
			if series == "" {
				series = seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 14))
			}
			if indicator == "" {
				indicator = rsi(full)
			}
			f.provider.set("time_series", series)
			f.provider.set("rsi", indicator)
			bars, err := f.daily.History(context.Background(), "AAPL", 3, rsiRequest())
			if !errors.Is(err, tc.want) || bars != nil {
				t.Fatalf("bars = %v, err = %v, want %v", bars, err, tc.want)
			}
		})
	}
}

func TestHistoryWindowSizes(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	bars, err := f.daily.History(context.Background(), "AAPL", 5, nil)
	if err != nil || len(bars) != 6 {
		t.Fatalf("6 closed rows include the predecessor: %v %v", bars, err)
	}
	f = newFixture(t, "2026-12-10T18:00:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows[:5]))
	bars, err = f.daily.History(context.Background(), "AAPL", 2, nil)
	if err != nil || len(bars) != 3 || bars[2].Date != "2026-12-09" {
		t.Fatalf("rows ending at the open session: %v %v", bars, err)
	}
}

func TestHistoryProviderFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
		blocks int
	}{
		{"http 429", http.StatusTooManyRequests, `{"code":429,"message":"You have run out of API credits for the current minute.","status":"error"}`, ErrRateLimited, 1},
		{"body 429", http.StatusOK, `{"code":429,"message":"You have run out of API credits.","status":"error"}`, ErrRateLimited, 1},
		{"http 429 without json", http.StatusTooManyRequests, `rate limited`, ErrRateLimited, 1},
		{"server error", http.StatusBadGateway, `<html>bad gateway</html>`, ErrUnavailable, 0},
		{"body 500", http.StatusOK, `{"code":500,"message":"internal","status":"error"}`, ErrUnavailable, 0},
		{"unknown symbol", http.StatusOK, `{"code":400,"message":"**symbol** not found: XXXX","status":"error"}`, ErrRejected, 0},
		{"invalid key", http.StatusUnauthorized, `{"code":401,"message":"**apikey** parameter is incorrect","status":"error"}`, ErrRejected, 0},
		{"plan limit", http.StatusOK, `{"code":403,"message":"plan","status":"error"}`, ErrRejected, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			f.provider.setStatus("time_series", tc.status, tc.body)
			_, err := f.daily.History(context.Background(), "AAPL", 3, nil)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if _, blocks := f.budget.counts(); blocks != tc.blocks {
				t.Fatalf("BlockCredits calls = %d, want %d", blocks, tc.blocks)
			}
			checkErrorText(t, err, f.provider.server.URL)
		})
	}
}

func checkErrorText(t *testing.T, err error, baseURL string) {
	t.Helper()
	text := err.Error()
	for _, secret := range []string{testKey, baseURL, "AAPL", "apikey", "symbol=", "credits for"} {
		if strings.Contains(text, secret) {
			t.Fatalf("error %q leaks %q", text, secret)
		}
	}
}

func TestHistoryTransportErrorsHideURL(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.server.Close()
	_, err := f.daily.History(context.Background(), "AAPL", 3, nil)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	checkErrorText(t, err, f.provider.server.URL)
}

func TestHistoryRefusesRedirects(t *testing.T) {
	var leaked sync.Mutex
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		leaked.Lock()
		elsewhere++
		leaked.Unlock()
	}))
	defer other.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer redirect.Close()
	client := &http.Client{}
	d := NewDaily(redirect.URL, testKey, client, &fakeBudget{})
	_, err := d.History(context.Background(), "AAPL", 3, nil)
	if err == nil || client.CheckRedirect != nil {
		t.Fatalf("err = %v, caller client mutated = %v", err, client.CheckRedirect != nil)
	}
	leaked.Lock()
	defer leaked.Unlock()
	if elsewhere != 0 {
		t.Fatal("request followed a redirect to another host")
	}
}

func TestNewDailyDefaults(t *testing.T) {
	d := NewDaily("", testKey, nil, &fakeBudget{})
	if d.baseURL != defaultBaseURL || d.client.Timeout != defaultTimeout || d.client.CheckRedirect == nil {
		t.Fatalf("defaults = %q %v", d.baseURL, d.client.Timeout)
	}
	unconfigured := NewDaily("http://127.0.0.1:1", "", nil, &fakeBudget{})
	if _, err := unconfigured.History(context.Background(), "AAPL", 3, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("missing key: err = %v", err)
	}
}

func TestHistoryWaitsForCredits(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.budget.waits = []time.Duration{20 * time.Millisecond}
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	started := time.Now()
	if _, err := f.daily.History(context.Background(), "AAPL", 3, nil); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) < 20*time.Millisecond {
		t.Fatal("call did not wait for the credit")
	}
	if takes, _ := f.budget.counts(); takes != 2 || f.provider.total() != 1 {
		t.Fatalf("takes = %d, calls = %d", takes, f.provider.total())
	}
}

func TestHistoryCancelledWhileWaitingForCredits(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.budget.waits = []time.Duration{time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.daily.History(ctx, "AAPL", 3, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if f.provider.total() != 0 {
		t.Fatal("a call was sent without a credit")
	}
}

func TestHistoryBudgetFailure(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.budget.err = errors.New("database is down")
	if _, err := f.daily.History(context.Background(), "AAPL", 3, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if f.provider.total() != 0 {
		t.Fatal("a call was sent without a credit")
	}
}

func TestHistoryCachesBriefly(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 14)))
	f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", lineRows(datesOf(aaplRows), "rsi", anyStrings(aaplRSI))))
	for range 3 {
		if _, err := f.daily.History(context.Background(), "AAPL", 3, rsiRequest()); err != nil {
			t.Fatal(err)
		}
	}
	if f.provider.total() != 2 {
		t.Fatalf("calls = %d, want 2 cached", f.provider.total())
	}
	f.clock.Set(mustTime(t, "2026-12-11T21:21:01Z"))
	if _, err := f.daily.History(context.Background(), "AAPL", 3, rsiRequest()); err != nil {
		t.Fatal(err)
	}
	if f.provider.total() != 4 {
		t.Fatalf("calls = %d, want refetch after TTL", f.provider.total())
	}
}

func TestHistoryCacheExpiresAtSessionClose(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:14:30Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	bars, err := f.daily.History(context.Background(), "AAPL", 3, nil)
	if err != nil || bars[3].Date != "2026-12-10" {
		t.Fatalf("before settle: %v %v", bars, err)
	}
	f.clock.Set(mustTime(t, "2026-12-11T21:15:00Z"))
	bars, err = f.daily.History(context.Background(), "AAPL", 3, nil)
	if err != nil || bars[3].Date != "2026-12-11" {
		t.Fatalf("after settle: %v %v", bars, err)
	}
	if f.provider.hit("time_series") != 2 {
		t.Fatalf("calls = %d, want a refetch at the session close", f.provider.hit("time_series"))
	}
}

func TestHistoryDoesNotCacheFailures(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.setStatus("time_series", http.StatusServiceUnavailable, `{"code":503,"status":"error"}`)
	if _, err := f.daily.History(context.Background(), "AAPL", 3, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	if _, err := f.daily.History(context.Background(), "AAPL", 3, nil); err != nil {
		t.Fatal(err)
	}
	if f.provider.hit("time_series") != 2 {
		t.Fatalf("calls = %d, want 2", f.provider.hit("time_series"))
	}
}

func TestHistoryCoalescesConcurrentCalls(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 14)))
	f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", lineRows(datesOf(aaplRows), "rsi", anyStrings(aaplRSI))))
	gate := make(chan struct{})
	f.provider.gate = gate
	const callers = 16
	errs := make(chan error, callers+1)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			bars, err := f.daily.History(context.Background(), "AAPL", 3, rsiRequest())
			if err == nil && bars[3].Values[pathLeft] != 40.60667 {
				err = errors.New("wrong value")
			}
			errs <- err
		})
	}
	cancelled, cancel := context.WithCancel(context.Background())
	wg.Go(func() {
		cancel()
		_, err := f.daily.History(cancelled, "AAPL", 3, rsiRequest())
		if !errors.Is(err, context.Canceled) {
			err = errors.New("cancelled caller did not stop")
		} else {
			err = nil
		}
		errs <- err
	})
	waitForHit(t, f.provider, "time_series")
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if f.provider.hit("time_series") != 1 || f.provider.hit("rsi") != 1 {
		t.Fatalf("calls = %d/%d, want 1/1", f.provider.hit("time_series"), f.provider.hit("rsi"))
	}
	if takes, _ := f.budget.counts(); takes != 2 {
		t.Fatalf("credits = %d, want one per shared request", takes)
	}
}

func TestHistorySharesFailureThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Hold the first flight at credit reservation until both callers join.
		budget := &fakeBudget{waits: []time.Duration{time.Second}}
		transport := pollTransport{"/time_series": "malformed"}
		d := NewDaily("https://fake.invalid", testKey, &http.Client{Transport: transport}, budget)
		defer d.Close()
		now := mustTime(t, "2026-12-11T21:20:00Z")
		d.now = func() time.Time { return now }
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := d.History(t.Context(), "AAPL", 3, nil)
				errs <- err
			}()
		}
		synctest.Wait()
		if takes, _ := budget.counts(); takes != 1 {
			t.Fatalf("reservations while waiting = %d, want 1", takes)
		}
		for range 2 {
			if err := <-errs; !errors.Is(err, ErrUnavailable) {
				t.Fatalf("shared error = %v", err)
			}
		}
		transport["/time_series"] = seriesBody(t, stockMeta, aaplRows)
		if _, err := d.History(t.Context(), "AAPL", 3, nil); err != nil {
			t.Fatal(err)
		}
		if takes, _ := budget.counts(); takes != 3 {
			t.Fatalf("reservations = %d, want one wait and two grants", takes)
		}
	})
}

func waitForHit(t *testing.T, p *provider, endpoint string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for p.hit(endpoint) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("provider was not called")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHistoryForexIndicatorWithoutZone(t *testing.T) {
	f := newFixture(t, "2026-12-12T15:00:00Z")
	rows := [][2]string{{"2026-12-09", "1.1631"}, {"2026-12-10", "1.1702"}, {"2026-12-11", "1.1739"}, {"2026-12-12", "1.1741"}}
	f.provider.set("time_series", seriesBody(t, forexMeta, earlierDates(t, rows, 19, false)))
	f.provider.set("sma", indicatorBody(t, forexMeta, "SMA", lineRows(datesOf(rows), "sma", []any{"1.16", "1.165", "1.17", "1.171"})))
	req := map[string]engine.IndicatorRequest{pathRight: {Name: "sma", Output: "sma", Params: map[string]any{"time_period": json.Number("20")}}}
	bars, err := f.daily.History(context.Background(), "EUR/USD", 1, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 || bars[1].Date != "2026-12-11" || bars[1].Values[pathRight] != 1.17 {
		t.Fatalf("bars = %+v", bars)
	}
	if !bars[1].ClosedAt.Equal(mustTime(t, "2026-12-12T00:00:00Z")) {
		t.Fatalf("closedAt = %v", bars[1].ClosedAt)
	}
}

type blockingBudget struct {
	fakeBudget
	release chan struct{}
}

func (b *blockingBudget) TakeCredit(ctx context.Context) (time.Duration, error) {
	_, _ = b.fakeBudget.TakeCredit(ctx)
	<-ctx.Done()
	<-b.release // simulate cleanup after cancellation
	return 0, ctx.Err()
}

func TestDailyCloseJoinsSharedRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := &blockingBudget{release: make(chan struct{})}
		d := NewDaily("", testKey, nil, budget)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var callers sync.WaitGroup
		history := func(ctx context.Context) {
			callers.Go(func() {
				if _, err := d.History(ctx, "AAPL", 3, nil); !errors.Is(err, context.Canceled) {
					t.Errorf("History returned %v, want cancellation", err)
				}
			})
		}
		history(ctx)
		synctest.Wait()
		cancel()
		callers.Wait()
		// The first caller has left. A second caller can still join the flight.
		history(t.Context())
		synctest.Wait()
		closed := make(chan struct{}, 2)
		for range 2 {
			go func() {
				d.Close()
				closed <- struct{}{}
			}()
		}
		synctest.Wait()
		if len(closed) != 0 {
			t.Error("Close returned before credit cleanup")
		}
		close(budget.release)
		<-closed
		<-closed
		history(t.Context())
		callers.Wait()
		d.Close()
		if takes, _ := budget.counts(); takes != 1 {
			t.Fatalf("TakeCredit called %d times, want one shared request", takes)
		}
	})
}

func TestHistoryReadinessFromFirstClosedCandle(t *testing.T) {
	for _, tc := range []struct {
		method, line string
		params       map[string]any
		first        int
	}{
		{"rsi", "rsi", nil, 15},
		{"rsi", "rsi", map[string]any{"time_period": json.Number("2.0")}, 3},
		{"roc", "roc", map[string]any{"time_period": 2}, 3},
		{"sma", "sma", map[string]any{"time_period": 4}, 4},
		{"ema", "ema", nil, 9},
		{"bbands", "upper_band", nil, 20},
		{"macd", "macd", nil, 33},
		{"macd", "macd_signal", map[string]any{"fast_period": 3, "slow_period": 7, "signal_period": 3}, 8},
		{"macd", "macd_hist", map[string]any{"fast_period": 3, "slow_period": 7, "signal_period": 3}, 9},
	} {
		t.Run(tc.line, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			rows := earlierSessions(t, aaplRows[3:], tc.first-2)
			f.provider.set("time_series", seriesBody(t, stockMeta, rows))
			f.provider.set("earliest_timestamp", `{"datetime":"`+rows[0][0]+`"}`)
			// A nonzero padding value is cold. Both subsequent zeros are real.
			values := lineRows(datesOf(aaplRows[3:]), tc.line, []any{27, "0.00", 0})
			f.provider.set(tc.method, indicatorBody(t, stockMeta, tc.method, values))
			req := map[string]engine.IndicatorRequest{pathLeft: {Name: tc.method, Output: tc.line, Params: tc.params}}
			bars, err := f.daily.History(t.Context(), "AAPL", 2, req)
			if err != nil || len(bars) != 3 {
				t.Fatalf("History = %+v, %v", bars, err)
			}
			for i, b := range bars {
				if value, ok := b.Values[pathLeft]; ok != (i > 0) || value != 0 {
					t.Fatalf("unexpected value on %s: %+v", b.Date, b.Values)
				}
			}
			checkQuery(t, f.provider, "earliest_timestamp", map[string]string{"symbol": "AAPL", "interval": "1day"})
		})
	}
}

func TestHistoryROCPredecessorAndOpenCandle(t *testing.T) {
	f := newFixture(t, "2026-12-11T20:00:00Z")
	rows := [][2]string{{"2026-12-07", "10"}, {"2026-12-08", "12"}, {"2026-12-09", "10"}, {"2026-12-10", "15"}, {"2026-12-11", "30"}}
	f.provider.set("time_series", seriesBody(t, stockMeta, rows))
	values := lineRows(datesOf(rows[2:]), "roc", []any{0, 25, 200})
	values[0], values[1] = values[1], values[0] // the order differs from /time_series
	f.provider.set("roc", indicatorBody(t, stockMeta, "ROC", values))
	req := map[string]engine.IndicatorRequest{pathLeft: {Name: "roc", Output: "roc", Params: map[string]any{"time_period": 2}}}
	bars, err := f.daily.History(t.Context(), "AAPL", 1, req)
	if err != nil || len(bars) != 2 {
		t.Fatalf("History = %+v, %v", bars, err)
	}
	if v, ok := bars[0].Values[pathLeft]; !ok || v != 0 || bars[0].Date != "2026-12-09" || bars[1].Date != "2026-12-10" || bars[1].Values[pathLeft] != 25 {
		t.Fatalf("wrong crossing pair: %+v", bars)
	}
	if f.provider.total() != 2 {
		t.Fatal("sufficient pre-window history should require no listing lookup")
	}
}

func TestHistoryIncompleteInputs(t *testing.T) {
	for _, tc := range []struct {
		name, start string
		status      int
		want        error
	}{
		{"confirmed cold", "2026-12-04", 200, nil},
		{"truncated page", "2025-12-04", 200, ErrInconsistent},
		{"missing first date", "", 200, ErrInconsistent},
		{"indicator outage", "2026-12-04", 503, ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
			f.provider.set("earliest_timestamp", `{"datetime":"`+tc.start+`"}`)
			f.provider.setStatus("rsi", tc.status, indicatorBody(t, stockMeta, "RSI", nil))
			bars, err := f.daily.History(t.Context(), "AAPL", 30, rsiRequest())
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if err == nil && (len(bars) != len(aaplRows) || len(bars[len(bars)-1].Values) != 0) {
				t.Fatalf("cold history = %+v", bars)
			}
		})
	}
}

func TestHistoryMissingReadyPredecessor(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 14)))
	f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", lineRows(datesOf(aaplRows[3:]), "rsi", anyStrings(aaplRSI[3:]))))
	if _, err := f.daily.History(t.Context(), "AAPL", 3, rsiRequest()); !errors.Is(err, ErrInconsistent) {
		t.Fatalf("err = %v, want missing predecessor", err)
	}
}

func TestHistoryListingLookupFailure(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	f.provider.setStatus("earliest_timestamp", http.StatusTooManyRequests, "rate limited")
	if _, err := f.daily.History(t.Context(), "AAPL", 30, nil); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("short price history with failed confirmation: %v", err)
	}
	if takes, blocks := f.budget.counts(); takes != 2 || blocks != 1 {
		t.Fatalf("takes = %d, blocks = %d", takes, blocks)
	}
}

func TestHistoryShortenedSessionWithoutNextRow(t *testing.T) {
	for _, tc := range []struct{ prior, date, closeAt string }{
		{"2025-07-02", "2025-07-03", "2025-07-03T17:00:00Z"},
		{"2026-11-25", "2026-11-27", "2026-11-27T18:00:00Z"},
		{"2026-12-23", "2026-12-24", "2026-12-24T18:00:00Z"},
	} {
		t.Run(tc.date, func(t *testing.T) {
			at := mustTime(t, tc.closeAt)
			f := newFixture(t, tc.closeAt)
			rows := earlierSessions(t, [][2]string{{tc.prior, "101"}, {tc.date, "99"}}, 1)
			f.provider.set("time_series", seriesBody(t, stockMeta, rows))
			f.clock.Set(at.Add(sessionSettle - time.Second))
			bars, err := f.daily.History(t.Context(), "AAPL", 1, nil)
			if err != nil || len(bars) != 2 || bars[1].Date != tc.prior {
				t.Fatalf("before confirmation: %+v, %v", bars, err)
			}
			f.clock.Set(at.Add(sessionSettle))
			bars, err = f.daily.History(t.Context(), "AAPL", 1, nil)
			if err != nil || len(bars) != 2 || bars[1].Date != tc.date || !bars[1].ClosedAt.Equal(at) || f.provider.total() != 2 {
				t.Fatalf("after confirmation: %+v, %v, calls %d", bars, err, f.provider.total())
			}
		})
	}
}
