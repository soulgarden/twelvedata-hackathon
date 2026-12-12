package repository

import (
	"errors"
	"maps"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const rejectedBody = `{"status":"error","code":401,"message":"` + testKey + ` symbol=AAPL"}`

func TestRejectedKeyStopsNewReservations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"HTTP", http.StatusUnauthorized, "unreadable " + testKey},
		{"provider", http.StatusOK, rejectedBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			f.provider.setStatus("time_series", tc.status, tc.body)
			rejected := func(symbol string) {
				bars, err := f.daily.History(t.Context(), symbol, 3, nil)
				if !errors.Is(err, ErrRejected) || bars != nil {
					t.Errorf("History returned %v, %v", bars, err)
					return
				}
				checkErrorText(t, err, f.provider.server.URL)
			}
			rejected("AAPL")
			f.clock.Set(f.clock.Now().Add(24 * time.Hour))
			f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
			var wg sync.WaitGroup
			for _, symbol := range []string{"MSFT", "AAPL", "BTC/USD", "EUR/USD"} {
				wg.Go(func() { rejected(symbol) })
			}
			wg.Wait()
			if takes, blocks := f.budget.counts(); takes != 1 || blocks != 0 || f.provider.total() != 1 {
				t.Fatalf("rejected key: takes=%d, blocks=%d, calls=%d", takes, blocks, f.provider.total())
			}

			// A replacement configuration owns a new client and access state.
			replacement := NewDaily(f.provider.server.URL, testKey, f.provider.server.Client(), f.budget)
			t.Cleanup(replacement.Close)
			replacement.now = f.clock.Now
			if _, err := replacement.History(t.Context(), "AAPL", 3, nil); err != nil {
				t.Fatalf("replacement client: %v", err)
			}
		})
	}
}

func TestRejectedKeyWhileWaitingForCredits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := &fakeBudget{waits: []time.Duration{time.Minute}}
		d := NewDaily("", testKey, nil, budget)
		defer d.Close()
		done := make(chan error, 1)
		go func() { done <- d.acquire(t.Context(), newRequest("time_series", "AAPL", 10)) }()
		synctest.Wait()
		_, err := d.classify(t.Context(), newRequest("rsi", "MSFT", 10), http.StatusOK, []byte(rejectedBody))
		if !errors.Is(err, ErrRejected) || !errors.Is(<-done, ErrRejected) {
			t.Fatal("waiting caller missed key rejection")
		}
		if takes, _ := budget.counts(); takes != 1 {
			t.Fatalf("retried a credit reservation %d times", takes-1)
		}
	})
}

func TestPriceDenialAppliesAcrossWindows(t *testing.T) {
	f := newFixture(t, "2026-12-11T21:20:00Z")
	f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
	if _, err := f.daily.History(t.Context(), "AAPL", 1, nil); err != nil {
		t.Fatal(err)
	}
	f.provider.setStatus("time_series", http.StatusForbidden, rejectedBody)
	for _, tc := range []struct {
		symbol string
		days   int
	}{{"AAPL", 3}, {"AAPL", 1}, {"aapl", 2}} {
		if bars, err := f.daily.History(t.Context(), tc.symbol, tc.days, nil); !errors.Is(err, ErrRejected) || bars != nil {
			t.Fatalf("denied resource: %v, %v", bars, err)
		}
	}
	if takes, _ := f.budget.counts(); takes != 2 || f.provider.total() != 2 {
		t.Fatalf("repeated price requests: takes=%d, calls=%d", takes, f.provider.total())
	}
}

func TestForbiddenOnlyBacksOffAffectedResource(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"HTTP status wins over conflicting body", http.StatusForbidden, rejectedBody},
		{"provider", http.StatusOK, `{"status":"error","code":403,"message":"401 ` + testKey + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			start := f.clock.Now()
			setPrices := func(symbol string) {
				m := maps.Clone(stockMeta)
				m["symbol"] = symbol
				f.provider.set("time_series", seriesBody(t, m, earlierSessions(t, aaplRows, 14)))
				f.provider.set("rsi", indicatorBody(t, m, "RSI", lineRows(datesOf(aaplRows), "rsi", anyStrings(aaplRSI))))
			}
			setPrices("AAPL")
			f.provider.setStatus("rsi", tc.status, tc.body)
			rejected := func(days, period int) {
				req := rsiRequest()
				req[pathLeft].Params["time_period"] = period
				_, err := f.daily.History(t.Context(), "AAPL", days, req)
				if !errors.Is(err, ErrRejected) {
					t.Fatalf("expected refusal, got %v", err)
				}
				checkErrorText(t, err, f.provider.server.URL)
			}
			rejected(3, 14)
			f.clock.Set(start.Add(2 * cacheTTL))
			rejected(2, 7)
			if takes, blocks := f.budget.counts(); takes != 2 || blocks != 0 || f.provider.total() != 2 {
				t.Fatalf("repeated forbidden call: takes=%d, blocks=%d, calls=%d", takes, blocks, f.provider.total())
			}
			history := func(symbol string, req map[string]engine.IndicatorRequest) {
				if _, err := f.daily.History(t.Context(), symbol, 3, req); err != nil {
					t.Fatalf("unaffected history on %s: %v", symbol, err)
				}
			}
			history("AAPL", nil)
			setPrices("MSFT")
			history("MSFT", rsiRequest())
			setPrices("AAPL")
			f.clock.Set(start.Add(forbiddenTTL))
			history("AAPL", rsiRequest())
			if f.provider.hit("rsi") != 3 {
				t.Fatalf("expected denied, independent and recovered calls, got %d", f.provider.hit("rsi"))
			}
		})
	}
}

func TestAmbiguousFailureDoesNotDisableKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"transient HTTP status", http.StatusBadGateway, rejectedBody},
		{"malformed envelope", http.StatusOK, rejectedBody + " garbage"},
		{"message only", http.StatusOK, `{"status":"error","code":400,"message":"401 ` + testKey + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "2026-12-11T21:20:00Z")
			f.provider.setStatus("time_series", tc.status, tc.body)
			_, err := f.daily.History(t.Context(), "AAPL", 3, nil)
			if err == nil {
				t.Fatal("expected source failure")
			}
			checkErrorText(t, err, f.provider.server.URL)
			f.provider.set("time_series", seriesBody(t, stockMeta, aaplRows))
			if _, err := f.daily.History(t.Context(), "AAPL", 3, nil); err != nil {
				t.Fatalf("retry after ambiguous failure: %v", err)
			}
		})
	}
}
