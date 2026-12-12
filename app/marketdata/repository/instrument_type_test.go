package repository

import (
	"maps"
	"testing"
	"time"
)

func TestHistoryInstrumentTypeFromSeries(t *testing.T) {
	for _, kind := range []string{"ETF", "Common Stock", ""} {
		f := newFixture(t, "2026-12-11T21:20:00Z")
		m := maps.Clone(stockMeta)
		if kind == "" {
			delete(m, "type")
		} else {
			m["type"] = kind
		}
		f.provider.set("time_series", seriesBody(t, m, aaplRows))
		bars, err := f.daily.History(t.Context(), "AAPL", 2, nil)
		if err != nil {
			t.Fatal(err)
		}
		live, err := f.daily.LiveHistory(t.Context(), "AAPL", 2, nil, time.Time{}, "")
		if err != nil || len(bars) != 3 || len(live) != 3 {
			t.Fatalf("replay %+v, live %+v, %v", bars, live, err)
		}
		for _, b := range append(bars, live...) {
			if b.InstrumentType != kind {
				t.Fatalf("got %q, want %q", b.InstrumentType, kind)
			}
		}
		if f.provider.total() != 1 {
			t.Fatalf("requests: %d", f.provider.total())
		}
	}
}
