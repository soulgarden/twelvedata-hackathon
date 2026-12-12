package repository

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

func TestHistoryLatestStockSession(t *testing.T) {
	for _, tc := range []struct {
		name, now string
		prices    [][2]string
		wantLast  string
	}{
		{"open Friday", "2026-12-11T20:00:00Z", aaplRows[:5], "2026-12-10"},
		{"Friday settling", "2026-12-11T21:14:59Z", aaplRows[:5], "2026-12-10"},
		{"Friday settled without price", "2026-12-11T21:15:00Z", aaplRows[:5], ""},
		{"Friday missing on Sunday", "2026-12-13T23:00:00Z", aaplRows[:5], ""},
		{"Friday final without weekend rows", "2026-12-13T23:00:00Z", aaplRows, "2026-12-11"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.now)
			f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, tc.prices, 14)))
			rows := lineRows(datesOf(aaplRows), "rsi", anyStrings(aaplRSI))
			// Include pre-window history and put Friday in the middle of the response.
			rows[2], rows[5] = rows[5], rows[2]
			f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", rows))

			bars, err := f.daily.History(t.Context(), "AAPL", 3, rsiRequest())
			if tc.wantLast == "" {
				if bars != nil || !errors.Is(err, ErrInconsistent) || !errors.Is(err, engine.ErrUnavailable) {
					t.Fatalf("stale prices: bars=%v, error=%v", bars, err)
				}
				return
			}
			if err != nil || len(bars) != 4 || bars[3].Date != tc.wantLast {
				t.Fatalf("want window through %s: bars=%v, error=%v", tc.wantLast, bars, err)
			}
		})
	}
}

func TestHistoryMissingCalendarDay(t *testing.T) {
	// Leave enough earlier prices to fill the window even with one missing.
	rows := earlierDates(t, [][2]string{{"2026-12-11", "100"}}, 47, false)
	for _, tc := range []struct {
		name, missing string
		meta          map[string]any
		open          bool
		indicators    map[string]engine.IndicatorRequest
	}{
		{"D10 interior", "2026-12-09", cryptoMeta, true, nil},
		{"last closed without open", "2026-12-11", cryptoMeta, false, nil},
		{"last closed with open", "2026-12-11", forexMeta, true, nil},
		{"forex weekend", "2026-12-06", forexMeta, false, nil},
		{"crossing predecessor", "2026-11-11", cryptoMeta, false, nil},
		{"indicator warm-up", "2026-11-01", forexMeta, true, rsiRequest()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-12T00:02:00Z")
			var prices [][2]string
			for _, row := range rows {
				if row[0] != tc.missing {
					prices = append(prices, row)
				}
			}
			if tc.open {
				prices = append(prices, [2]string{"2026-12-12", "101"})
			}
			f.provider.set("time_series", seriesBody(t, tc.meta, prices))
			bars, err := f.daily.History(t.Context(), tc.meta["symbol"].(string), 30, tc.indicators)
			if !errors.Is(err, ErrInconsistent) || !errors.Is(err, engine.ErrUnavailable) || bars != nil || f.provider.total() != 1 {
				t.Fatalf("missing %s: bars=%v, error=%v, calls=%d", tc.missing, bars, err, f.provider.total())
			}
		})
	}
}

func TestHistoryShortCalendarAcrossSettlement(t *testing.T) {
	f := newFixture(t, "2026-12-12T00:01:59Z")
	prices := [][2]string{{"2026-12-10", "100"}, {"2026-12-12", "102"}}
	f.provider.set("time_series", seriesBody(t, cryptoMeta, prices))
	f.provider.set("earliest_timestamp", `{"datetime":"2026-12-10"}`)
	bars, err := f.daily.History(t.Context(), "BTC/USD", 30, nil)
	if err != nil || len(bars) != 1 || bars[0].Date != "2026-12-10" {
		t.Fatalf("confirmed short history before settlement: %v, %v", bars, err)
	}
	f.clock.Set(mustTime(t, "2026-12-12T00:02:00Z"))
	bars, err = f.daily.History(t.Context(), "BTC/USD", 30, nil)
	if !errors.Is(err, ErrInconsistent) || bars != nil || f.provider.hit("time_series") != 2 {
		t.Fatalf("stale history after settlement: %v, %v", bars, err)
	}
}

func TestHistoryFirstCalendarCandleStillOpen(t *testing.T) {
	f := newFixture(t, "2026-12-12T14:00:00Z")
	f.provider.set("time_series", seriesBody(t, cryptoMeta, [][2]string{{"2026-12-12", "100"}}))
	f.provider.set("earliest_timestamp", `{"datetime":"2026-12-12"}`)
	bars, err := f.daily.History(t.Context(), "BTC/USD", 30, nil)
	if err != nil || len(bars) != 0 || f.provider.hit("earliest_timestamp") != 1 {
		t.Fatalf("new listing: %v, %v", bars, err)
	}
}

func TestHistoryD11RequiredRSI(t *testing.T) {
	eth := maps.Clone(cryptoMeta)
	eth["symbol"] = "ETH/USD"
	prices := earlierDates(t, [][2]string{{"2026-12-11", "100"}}, 44, false)
	for _, tc := range []struct {
		name    string
		value   any
		missing bool
	}{
		{"missing key", nil, true},
		{"explicit null", json.RawMessage("null"), false},
		{"overflow", "1e400", false},
		{"underflow", "1e-400", false},
		{"undefined", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-12T14:00:00Z")
			f.provider.set("time_series", seriesBody(t, eth, prices))
			var rows []map[string]any
			for _, date := range datesOf(prices[14:]) {
				row := map[string]any{"datetime": date, "rsi": "20"}
				if date == "2026-12-04" {
					if tc.missing {
						delete(row, "rsi")
					} else {
						row["rsi"] = tc.value
					}
				}
				rows = append(rows, row)
			}
			f.provider.set("rsi", indicatorBody(t, eth, "RSI", rows))
			bars, err := f.daily.History(t.Context(), "ETH/USD", 30, rsiRequest())
			if tc.missing {
				if !errors.Is(err, ErrInconsistent) || !errors.Is(err, engine.ErrUnavailable) || bars != nil {
					t.Fatalf("missing ready RSI: %v, %v", bars, err)
				}
				return
			}
			if err != nil || len(bars) != 31 || bars[0].Date != "2026-11-11" || bars[30].Date != "2026-12-11" {
				t.Fatalf("window: %v, %v", bars, err)
			}
			for _, b := range bars {
				if _, ok := b.Values[pathLeft]; ok != (b.Date != "2026-12-04") {
					t.Fatalf("unexpected values on %s: %v", b.Date, b.Values)
				}
			}
		})
	}
}

func TestHistoryLineAvailability(t *testing.T) {
	for _, tc := range []struct {
		method, line string
		params       map[string]any
		optional     bool
	}{
		{"ichimoku", "senkou_span_a", nil, true},
		{"ichimoku", "senkou_span_b", nil, true},
		{"ichimoku", "chikou_span", nil, true},
		{"ichimoku", "tenkan_sen", nil, false},
		{"ichimoku", "kijun_sen", nil, false},
		{"vwap", "vwap_upper", map[string]any{"sd": 2, "sd_time_period": 9}, false},
		{"maxindex", "maxidx", nil, false},
		{"sma", "sma", map[string]any{"time_period": 2}, true}, // first candle is cold
	} {
		t.Run(tc.line, func(t *testing.T) {
			f := newFixture(t, "2026-12-12T14:00:00Z")
			f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows[4:]))
			f.provider.set("earliest_timestamp", `{"datetime":"2026-12-10"}`)
			rows := lineRows(datesOf(aaplRows[4:]), tc.line, []any{nil, "0"})
			f.provider.set(tc.method, indicatorBody(t, stockMeta, tc.method, rows))
			req := map[string]engine.IndicatorRequest{pathLeft: {Name: tc.method, Output: tc.line, Params: tc.params}}
			bars, err := f.daily.History(t.Context(), "AAPL", 1, req)
			if !tc.optional {
				if !errors.Is(err, ErrInconsistent) || bars != nil {
					t.Fatalf("missing required predecessor line: %v, %v", bars, err)
				}
				return
			}
			if err != nil || len(bars) != 2 || len(bars[0].Values) != 0 || len(bars[1].Values) != 1 {
				t.Fatalf("optional or cold line: %v, %v", bars, err)
			}
		})
	}
}

func TestHistoryLongExactInteger(t *testing.T) {
	f := newFixture(t, "2026-12-12T14:00:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	f.provider.set("sma", indicatorBody(t, stockMeta, "SMA", lineRows(datesOf(aaplRows), "sma", anyStrings(aaplRSI))))
	original := json.Number("0." + strings.Repeat("0", 99999) + "1e100000")
	params := map[string]any{"time_period": original}
	req := map[string]engine.IndicatorRequest{
		pathLeft:  {Name: "sma", Output: "sma", Params: params},
		pathRight: {Name: "sma", Output: "sma", Params: map[string]any{"time_period": 1}},
	}
	bars, err := f.daily.History(t.Context(), "AAPL", 2, req)
	if err != nil || len(bars) != 3 || len(bars[0].Values) != 2 || f.provider.hit("sma") != 1 || params["time_period"] != original {
		t.Fatalf("long period: %v, %v, calls=%d", bars, err, f.provider.hit("sma"))
	}
	checkQuery(t, f.provider, "sma", map[string]string{"time_period": "1"})
}

func TestFormatNumberExactDigits(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"-0.00e100000", "0"},
		{"-0.00120E+5", "-120"},
		{"9007199254740993.00", "9007199254740993"},
		{"1.00000000000000001", "1.00000000000000001"},
		{"1" + strings.Repeat("0", 100000) + "e-100000", "1"},
		{"0." + strings.Repeat("0", 99999) + "100000000000000001e100000", ""},
		{"0." + strings.Repeat("0", 9999) + "1e100000", ""},
		{"1e9223372036854775807", ""},
		{"null", ""},
		{"1.0x", ""},
	} {
		got, err := formatNumber(json.Number(tc.raw))
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("formatNumber(%.24s... length %d) = %q, %v, want %q", tc.raw, len(tc.raw), got, err, tc.want)
		}
	}
}
