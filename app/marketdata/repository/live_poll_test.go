package repository

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

type pollStore struct {
	engine.Store
	rule     engine.ScheduledRule
	attempts int
}

func (s *pollStore) ActiveRules(context.Context) ([]engine.ScheduledRule, error) {
	return []engine.ScheduledRule{s.rule}, nil
}

func (s *pollStore) SaveDaily(_ context.Context, _, symbol string, checks []engine.DailyCheck) error {
	s.attempts++
	if s.attempts == 1 {
		return engine.ErrUnavailable
	}
	s.rule.DailyDates[symbol] = checks[len(checks)-1].Date
	return nil
}

type pollTransport map[string]string

func (p pollTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(p[req.URL.Path]))}, nil
}

func TestRunDailyRetriesFailedSaveThenStopsSpending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Start at 23:58 UTC with today's candle present but not yet final.
		time.Sleep(24*time.Hour - 2*time.Minute)
		const symbol = "BTC/USD"
		const condition = `{"left":{"indicator":{"name":"sma","interval":"1day","time_period":2}},"op":"gt","right":{"value":0}}`
		today := time.Now().UTC().Format(time.DateOnly)
		rows := earlierDates(t, [][2]string{{today, "101"}}, 5, false)
		transport := pollTransport{
			"/time_series": seriesBody(t, cryptoMeta, rows),
			"/sma":         indicatorBody(t, cryptoMeta, "SMA", lineRows(datesOf(rows), "sma", []any{1, 2, 3, 4, 5, 6})),
		}
		budget := &fakeBudget{}
		d := NewDaily("https://fake.invalid", testKey, &http.Client{Transport: transport}, budget)
		defer d.Close()
		store := &pollStore{rule: engine.ScheduledRule{
			Rule:      engine.Rule{ID: "r", Symbols: []string{symbol}, Condition: []byte(condition)},
			CreatedAt: time.Now().Add(-time.Hour), DailyDates: map[string]string{},
		}}
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute+2*time.Second)
		defer cancel()
		if err := service.NewWithDaily(store, d).RunDaily(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		// One price/indicator pair each on startup, at settlement and on retry.
		if takes, _ := budget.counts(); takes != 6 || store.attempts != 2 || store.rule.DailyDates[symbol] != today {
			t.Fatalf("after retry: %d credits, %d writes, cursor %q", takes, store.attempts, store.rule.DailyDates[symbol])
		}
	})
}
