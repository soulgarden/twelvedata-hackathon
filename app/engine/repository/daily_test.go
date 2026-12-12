package repository

import (
	"context"
	_ "embed"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

//go:embed testdata/set_activation.sql
var setActivationSQL string

//go:embed testdata/reject_activation.sql
var rejectActivationSQL string

func TestDailyActivationFailurePreservesCommittedID(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	other := subscribe(t, s, "ready", gt, fx)
	if _, err := s.pool.Exec(ctx, rejectActivationSQL); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	id := subscribe(t, s, "pending", daily, btc)
	end := activationTime()
	listed, err := s.List(ctx, "pending")
	if err != nil || len(listed) != 1 || listed[0].ID != id || id == "" {
		t.Fatalf("committed creation: %q, %+v, %v", id, listed, err)
	}
	if got := active(t, s); len(got) != 1 || got[0].ID != other {
		t.Fatalf("pending activation affected ready rules: %+v", got)
	}
	now := time.Now().UTC()
	checks := []engine.DailyCheck{{Date: now.Format(time.DateOnly), ClosedAt: now, Matched: true}}
	if err := s.SaveDaily(ctx, id, btc, checks); err != nil {
		t.Fatal(err)
	}
	rules := active(t, s)
	if len(rules) != 2 || rules[1].ID != id || rules[1].CreatedAt.Before(start) || rules[1].CreatedAt.After(end) ||
		len(rules[1].DailyDates) != 0 || len(readAlerts(t, s, "pending", nil)) != 0 {
		t.Fatalf("retry moved the boundary or accepted an unconfirmed close: %+v", rules)
	}
	revision := s.LiveRevision()
	failed, err := s.Create(ctx, "rollback", engine.Rule{Name: "test", Symbols: []string{btc}, Condition: []byte(daily)})
	if err == nil || failed != "" || s.LiveRevision() != revision {
		t.Fatalf("failed COMMIT reported success: %q, %v", failed, err)
	}
	if !reflect.DeepEqual(active(t, s), rules) || !reflect.DeepEqual(active(t, reopen(t, s)), rules) {
		t.Fatal("retry or restart changed confirmed rules")
	}
}

func TestDailyActivationExcludesCloseDuringCommit(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	if _, err := s.pool.Exec(ctx, holdRuleCommitSQL); err != nil {
		t.Fatal(err)
	}
	var id string
	var closed time.Time
	duringCommit(t, s, func(ctx context.Context) error {
		var err error
		id, err = s.Create(ctx, "owner", engine.Rule{Name: "daily", Symbols: []string{btc}, Condition: []byte(daily)})
		return err
	}, func(context.Context) {
		closed = time.Now().UTC()
	})
	rules := active(t, s)
	if len(rules) != 1 || rules[0].CreatedAt.Before(closed) {
		t.Fatalf("rule activated before commit, close %v: %+v", closed, rules)
	}
	s = reopen(t, s)
	if !reflect.DeepEqual(rules, active(t, s)) {
		t.Fatal("restart moved the confirmed daily boundary")
	}
	checks := []engine.DailyCheck{{Date: closed.Format(time.DateOnly), ClosedAt: closed, Matched: true}}
	if err := s.SaveDaily(ctx, id, btc, checks); err != nil {
		t.Fatal(err)
	}
	if len(readAlerts(t, s, "owner", nil)) != 0 || len(active(t, s)[0].DailyDates) != 0 {
		t.Fatal("pre-commit close changed the daily latch or cursor")
	}
}

func TestDailyCursorAndLatchPerSymbol(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	id := subscribe(t, s, "owner", daily, btc, fx)
	start := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -10)
	if _, err := s.pool.Exec(ctx, setActivationSQL, id, start); err != nil {
		t.Fatal(err)
	}
	check := func(day int, match bool) engine.DailyCheck {
		closeTime := start.AddDate(0, 0, day)
		// This symbol closes at midnight UTC following the trading date.
		return engine.DailyCheck{Date: closeTime.AddDate(0, 0, -1).Format(time.DateOnly), ClosedAt: closeTime, Matched: match, Values: map[string]any{"day": day}}
	}
	first := []engine.DailyCheck{check(2, true), check(0, true), check(1, true), check(2, false)}
	if err := s.Delete(ctx, "other", id); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("foreign deletion: %v", err)
	}
	if err := s.SaveDaily(ctx, id, btc, first); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	got := active(t, s)
	if len(got) != 1 || !got[0].CreatedAt.Equal(start) || !reflect.DeepEqual(got[0].DailyDates, map[string]string{btc: check(2, true).Date}) {
		t.Fatalf("reopened schedule: %+v", got)
	}
	second := []engine.DailyCheck{check(2, false), check(3, true), check(4, false), check(5, true), check(20, true)}
	done := make(chan error, 4)
	for _, symbol := range []string{btc, fx, btc, fx} {
		go func() { done <- s.SaveDaily(ctx, id, symbol, second) }()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	got = active(t, s)
	lastDate := check(5, true).Date
	if len(got) != 1 || !reflect.DeepEqual(got[0].DailyDates, map[string]string{btc: lastDate, fx: lastDate}) {
		t.Fatalf("cursor advanced incorrectly: %+v", got)
	}
	alerts := readAlerts(t, s, "owner", nil)
	want := map[string][]int{btc: {1, 5}, fx: {3, 5}}
	for _, alert := range alerts {
		days := want[alert.Symbol]
		if len(days) == 0 || alert.RuleID != id || alert.Values["day"] != float64(days[0]) || alert.TriggeredAt != check(days[0], true).ClosedAt.Format(time.RFC3339) {
			t.Fatalf("unexpected daily alert: %+v", alert)
		}
		want[alert.Symbol] = days[1:]
	}
	if len(alerts) != 4 {
		t.Fatalf("expected 4 alerts, missing: %+v", want)
	}

	bad := check(7, true)
	bad.Values["day"] = math.NaN()
	if err := s.SaveDaily(ctx, id, btc, []engine.DailyCheck{check(6, false), bad}); err == nil {
		t.Fatal("invalid snapshot was committed")
	}
	if got := active(t, s); got[0].DailyDates[btc] != lastDate {
		t.Fatalf("failed alert advanced cursor: %+v", got)
	}
	if err := s.Delete(ctx, "owner", id); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDaily(ctx, id, btc, []engine.DailyCheck{check(6, false), check(7, true)}); err != nil {
		t.Fatal(err)
	}
	if got := active(t, s); len(got) != 0 {
		t.Fatalf("deleted rule scheduled: %+v", got)
	}
	if got := readAlerts(t, s, "owner", nil); !reflect.DeepEqual(got, alerts) {
		t.Fatalf("stale worker changed alerts: %+v", got)
	}
}

type dailyHistory []engine.DailyBar

func (h dailyHistory) History(context.Context, string, int, map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
	return h, nil
}

// Stop the real scheduler after one committed catch-up rather than waiting
// for the next polling interval.
type onePoll struct {
	*Store
	stop context.CancelFunc
}

func (s onePoll) SaveDaily(ctx context.Context, id, symbol string, checks []engine.DailyCheck) error {
	defer s.stop()
	return s.Store.SaveDaily(ctx, id, symbol, checks)
}

func TestDailyPollAndPrivateReplay(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	id := subscribe(t, s, "owner", daily, btc)
	start := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -8)
	if _, err := s.pool.Exec(t.Context(), setActivationSQL, id, start); err != nil {
		t.Fatal(err)
	}
	var history dailyHistory
	for i, value := range []float64{98, 101, 103, 99, 104} {
		closed := start.AddDate(0, 0, i)
		history = append(history, engine.DailyBar{
			Date: closed.AddDate(0, 0, -1).Format(time.DateOnly), ClosedAt: closed, Close: 50,
			Values: map[string]float64{"condition.left": value},
		})
	}
	poll := func(store *Store, bars dailyHistory) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := service.NewWithDaily(onePoll{store, cancel}, bars).RunDaily(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("scheduler: %v", err)
		}
	}
	poll(s, history[:2])
	s = reopen(t, s)
	before := readAlerts(t, s, "owner", nil)
	if len(before) != 1 {
		t.Fatalf("first close: %+v", before)
	}
	svc := service.NewWithDaily(s, history)
	replay, err := svc.Backtest(t.Context(), "owner", id, 4)
	if err != nil || len(replay) != 2 || replay[0].Date != history[1].Date || replay[1].Date != history[4].Date {
		t.Fatalf("replay: %+v, %v", replay, err)
	}
	if got := readAlerts(t, s, "owner", nil); !reflect.DeepEqual(got, before) || active(t, s)[0].DailyDates[btc] != history[1].Date {
		t.Fatalf("replay changed committed history: %+v", got)
	}
	poll(s, history)
	got := readAlerts(t, s, "owner", nil)
	if len(got) != 2 || !reflect.DeepEqual(got[0], before[0]) || !reflect.DeepEqual(got[1].Values, replay[1].Values) ||
		got[1].TriggeredAt != history[4].ClosedAt.Format(time.RFC3339) {
		t.Fatalf("live catch-up: %+v", got)
	}
}
