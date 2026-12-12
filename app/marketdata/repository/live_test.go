package repository

import (
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

func TestLiveHistoryWaitsForPublicationAndRefreshesPredecessor(t *testing.T) {
	f := newFixture(t, "2026-12-11T19:00:00Z")
	activation := mustTime(t, "2026-12-10T21:00:00Z")
	const cursor = "2026-12-10"
	poll := func() ([]engine.DailyBar, error) {
		return f.daily.LiveHistory(t.Context(), "AAPL", 3, rsiRequest(), activation, "")
	}
	prices := earlierSessions(t, aaplRows, 14)
	setPrices := func(n int) {
		f.provider.set("time_series", seriesBody(t, stockMeta, prices[:n]))
	}
	setRSI := func(n int) {
		rows := lineRows(datesOf(aaplRows[:n]), "rsi", anyStrings(aaplRSI[:n]))
		f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", rows))
	}
	setPrices(len(prices) - 1)
	setRSI(5)
	if bars, err := poll(); err != nil || len(bars) != 4 || bars[3].Date != cursor {
		t.Fatalf("initial history: %+v, %v", bars, err)
	}
	f.clock.Set(f.clock.Now().Add(62 * time.Second))
	if bars, err := poll(); err != nil || len(bars) != 0 || f.provider.total() != 2 {
		t.Fatalf("idle poll: %+v, %v, %d calls", bars, err, f.provider.total())
	}

	// Replay still observes revisions after the normal response TTL.
	prices[len(prices)-2][1] = "344"
	setPrices(len(prices) - 1)
	if bars, err := f.daily.History(t.Context(), "AAPL", 3, rsiRequest()); err != nil || len(bars) != 4 || bars[3].Close != 344 || f.provider.total() != 4 {
		t.Fatalf("replay: %+v, %v, %d calls", bars, err, f.provider.total())
	}
	f.clock.Set(mustTime(t, "2026-12-11T21:14:59Z"))
	if bars, err := poll(); err != nil || len(bars) != 0 || f.provider.total() != 4 {
		t.Fatalf("settling: %+v, %v, %d calls", bars, err, f.provider.total())
	}

	// Both feeds can agree on yesterday even after today's finality boundary.
	f.clock.Set(mustTime(t, "2026-12-11T21:15:00Z"))
	if bars, err := poll(); err != nil || len(bars) != 4 || bars[3].Date != cursor || f.provider.total() != 6 {
		t.Fatalf("late publication: %+v, %v, %d calls", bars, err, f.provider.total())
	}
	advance := func() { f.clock.Set(f.clock.Now().Add(62 * time.Second)) }
	advance()
	f.provider.setStatus("time_series", http.StatusTooManyRequests, "")
	if _, err := poll(); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("missed retry or 429: %v", err)
	}
	if _, blocks := f.budget.counts(); blocks != 1 {
		t.Fatalf("credit blocks = %d", blocks)
	}
	advance()
	prices[len(prices)-2][1] = "345"
	setPrices(len(prices))
	if _, err := poll(); !errors.Is(err, ErrInconsistent) {
		t.Fatalf("missing indicator: %v", err)
	}
	advance()
	setRSI(6)
	if bars, err := poll(); err != nil || len(bars) != 4 || bars[2].Close != 345 || bars[3].Date != "2026-12-11" || bars[3].Values[pathLeft] != 40.60667 {
		t.Fatalf("late close: %+v, %v", bars, err)
	}
	calls := f.provider.total()
	advance()
	if bars, err := f.daily.LiveHistory(t.Context(), "AAPL", 3, rsiRequest(), activation, "2026-12-11"); err != nil || len(bars) != 0 || f.provider.total() != calls {
		t.Fatalf("committed close: %+v, %v, %d calls", bars, err, f.provider.total())
	}
	// The same symbol can still have an uncommitted close or another rule
	// activated before that close, even if its first poll finishes later.
	for _, previous := range []string{cursor, ""} {
		bars, err := f.daily.LiveHistory(t.Context(), "AAPL", 3, rsiRequest(), activation, previous)
		if err != nil || len(bars) != 4 || bars[3].Date != "2026-12-11" {
			t.Fatalf("cursor %q missed catch-up: %+v, %v", previous, bars, err)
		}
	}
}

func TestLiveHistoryNextSession(t *testing.T) {
	for _, tc := range []struct {
		name, last, next, final string
		meta                    map[string]any
	}{
		{"spring DST weekend", "2026-03-06", "2026-03-09", "2026-03-09T20:15:00Z", stockMeta},
		{"autumn DST weekend", "2026-10-30", "2026-11-02", "2026-11-02T21:15:00Z", stockMeta},
		{"early close", "2026-12-23", "2026-12-24", "2026-12-24T18:15:00Z", stockMeta},
		{"Saturday crypto", "2026-12-11", "2026-12-12", "2026-12-13T00:02:00Z", cryptoMeta},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.last+"T22:00:00Z")
			if tc.meta["type"] == typeCrypto {
				f.clock.Set(mustTime(t, tc.next+"T00:02:00Z"))
			}
			rows := earlierSessions(t, [][2]string{{tc.last, "101"}}, 1)
			f.provider.set("time_series", seriesBody(t, tc.meta, rows))
			poll := func() ([]engine.DailyBar, error) {
				return f.daily.LiveHistory(t.Context(), tc.meta["symbol"].(string), 1, nil, time.Time{}, tc.last)
			}
			if bars, err := poll(); err != nil || len(bars) != 2 || bars[1].Date != tc.last {
				t.Fatalf("initial: %+v, %v", bars, err)
			}
			final := mustTime(t, tc.final)
			f.clock.Set(final.Add(-time.Second))
			if bars, err := poll(); err != nil || len(bars) != 0 || f.provider.total() != 1 {
				t.Fatalf("idle: %+v, %v, %d calls", bars, err, f.provider.total())
			}
			f.provider.set("time_series", seriesBody(t, tc.meta, append(rows, [2]string{tc.next, "102"})))
			f.clock.Set(final)
			if bars, err := poll(); err != nil || len(bars) != 2 || bars[1].Date != tc.next || f.provider.total() != 2 {
				t.Fatalf("next close: %+v, %v, %d calls", bars, err, f.provider.total())
			}
		})
	}
}

func TestLiveUnknownSessionBackoffDoesNotBlockReplay(t *testing.T) {
	f := newFixture(t, "2026-12-12T12:00:00Z")
	start := f.clock.Now()
	m := maps.Clone(stockMeta)
	m["mic_code"] = "UNKNOWN-" + testKey
	f.provider.set("time_series", seriesBody(t, m, earlierSessions(t, aaplRows, 14)))
	poll := func() ([]engine.DailyBar, error) {
		return f.daily.LiveHistory(t.Context(), "AAPL", 3, rsiRequest(), time.Time{}, "")
	}
	bars, err := poll()
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "unknown exchange session") || bars != nil || f.provider.total() != 1 {
		t.Fatalf("unknown venue: %+v, %v, %d calls", bars, err, f.provider.total())
	}
	checkErrorText(t, err, f.provider.server.URL)
	f.clock.Set(start.Add(62 * time.Second))
	if bars, err := poll(); err != nil || len(bars) != 0 || f.provider.total() != 1 {
		t.Fatalf("unexpected retry: %+v, %v, %d calls", bars, err, f.provider.total())
	}
	bars, err = f.daily.History(t.Context(), "AAPL", 3, nil)
	if err != nil || len(bars) != 4 || !bars[3].ClosedAt.IsZero() || bars[3].Date != "2026-12-11" {
		t.Fatalf("unknown venue replay: %+v, %v", bars, err)
	}
	f.clock.Set(start.Add(unknownSessionRetry))
	f.provider.set("time_series", seriesBody(t, stockMeta, earlierSessions(t, aaplRows, 14)))
	f.provider.set("rsi", indicatorBody(t, stockMeta, "RSI", lineRows(datesOf(aaplRows), "rsi", anyStrings(aaplRSI))))
	if bars, err := poll(); err != nil || len(bars) != 4 || !bars[3].ClosedAt.Equal(mustTime(t, "2026-12-11T21:00:00Z")) {
		t.Fatalf("recovered session: %+v, %v", bars, err)
	}
}
