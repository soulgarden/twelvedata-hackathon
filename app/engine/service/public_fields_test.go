package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

// Exercise F01–F03 against the organizer's local data. Keep numbers intact
// until the same field resolver used by the provider processes them.
func TestPublicFundamentals(t *testing.T) {
	dir := os.Getenv("EVAL_DIR")
	if dir == "" {
		dir = "../../twelvedata/hackathon-backend/evals"
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("../../..", dir)
	}
	read := func(name string, dest any) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) && os.Getenv("EVAL_DIR") == "" {
			t.Skip("set EVAL_DIR to the organizer's evals directory")
		}
		if err != nil {
			t.Fatal(err)
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(dest); err != nil {
			t.Fatal(err)
		}
	}

	type event struct{ Symbol, Date string }
	var cases struct {
		Fundamentals []struct {
			ID       string
			Rule     engine.Rule
			Days     int
			Expected []event
		}
	}
	var data struct {
		Candles map[string][]struct {
			Date  string
			Close float64
			SMA   float64 `json:"sma_20"`
			RSI   float64 `json:"rsi_14"`
		}
		Earnings map[string]any
	}
	read("public_cases.json", &cases)
	read("public_candles.json", &data)
	if len(cases.Fundamentals) != 3 {
		t.Fatalf("expected F01 through F03, got %d cases", len(cases.Fundamentals))
	}
	data.Earnings["SPY"] = map[string]any{"earnings": []any{}}
	src := fieldHistory{
		historyFunc: func(_ context.Context, symbol string, days int, req map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
			rows := data.Candles[symbol]
			if len(rows) <= days {
				return nil, fmt.Errorf("missing context for %s", symbol)
			}
			var bars []engine.DailyBar
			for _, row := range rows[len(rows)-days-1:] {
				values := make(map[string]float64)
				for path, r := range req {
					switch {
					case r.Name == "sma" && r.Params["time_period"] == json.Number("20"):
						values[path] = row.SMA
					case r.Name == "rsi" && r.Params["time_period"] == json.Number("14"):
						values[path] = row.RSI
					default:
						return nil, fmt.Errorf("unexpected indicator %+v", r)
					}
				}
				bars = append(bars, engine.DailyBar{Date: row.Date, Close: row.Close, Values: values})
			}
			return bars, nil
		},
		fields: func(symbol string, req map[string]engine.FieldRequest) (map[string]float64, error) {
			values := make(map[string]float64)
			for path, r := range req {
				if r.Endpoint != "earnings" {
					return nil, fmt.Errorf("unexpected endpoint %q", r.Endpoint)
				}
				if value, ok := r.Resolve(data.Earnings[symbol]); ok {
					values[path] = value
				}
			}
			return values, nil
		},
	}
	for _, tc := range cases.Fundamentals {
		t.Run(tc.ID, func(t *testing.T) {
			svc := NewWithDaily(replayRule(string(tc.Rule.Condition), tc.Rule.Symbols...), src)
			alerts, err := svc.Backtest(t.Context(), "u", "r", tc.Days)
			if err != nil {
				t.Fatal(err)
			}
			var got []event
			for _, alert := range alerts {
				got = append(got, event{alert.Symbol, alert.Date})
			}
			if !slices.Equal(got, tc.Expected) {
				t.Fatalf("got %v, want %v", got, tc.Expected)
			}
		})
	}
}
