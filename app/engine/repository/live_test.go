package repository

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

//go:embed testdata/live_corrections.sql
var liveCorrectionsSQL string

const (
	btc   = "BTC/USD"
	fx    = "EUR/USD"
	gt    = `{"left":{"price":{}},"op":"gt","right":{"value":100}}`
	cross = `{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}`
	daily = `{"left":{"indicator":{"name":"sma","interval":"1day","time_period":2}},"op":"gt","right":{"value":100}}`
)

func subscribe(t *testing.T, s *Store, user, condition string, symbols ...string) string {
	t.Helper()
	id, err := service.New(s).Create(t.Context(), user, engine.Rule{
		Name: "test", Symbols: symbols, Condition: []byte(condition),
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func reopen(t *testing.T, s *Store) *Store {
	t.Helper()
	config := s.pool.Config()
	s.pool.Close()
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return testStore(t, pool)
}

func active(t *testing.T, s *Store) []engine.ScheduledRule {
	t.Helper()
	rules, err := s.ActiveRules(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func appendLive(t *testing.T, s *Store, batch ...engine.LiveTick) {
	t.Helper()
	if err := s.AppendLive(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
}

func processLive(t *testing.T, s *Store, limit, want int) {
	t.Helper()
	ctx := t.Context()
	n, err := s.ProcessLive(ctx, limit, service.New(s).LiveBatch(ctx))
	if err != nil || n != want {
		t.Fatalf("processed %d, want %d, error %v", n, want, err)
	}
}

func TestPendingLiveOwnershipAndRetry(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	seed := engine.LiveTick{ID: "seed", Symbol: btc, Price: 99, ReceivedAt: time.Now().UTC().Add(-time.Hour),
		Minute: time.Now().UTC().Add(-time.Hour).Truncate(time.Minute), Revision: s.LiveRevision()}
	subscribe(t, s, "injected", gt, a)
	old := subscribe(t, s, "old", cross, btc)
	shared := subscribe(t, s, "other", gt, btc, a, fx)
	subscribe(t, s, "daily", daily, btc)
	during := seed
	during.ID, during.Price, during.ReceivedAt = "during", 101, time.Now().UTC().Truncate(time.Microsecond)
	during.Revision = s.LiveRevision()
	appendLive(t, s, seed, during)
	if err := s.Delete(ctx, "other", old); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}
	if err := s.Delete(ctx, "old", old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "old", old); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("deleted rule still visible: %v", err)
	}
	fresh := subscribe(t, s, "new", cross, btc)
	rules := active(t, s)
	if len(rules) != 3 || rules[0].ID != shared || !slices.Equal(rules[0].Symbols, []string{btc, a, fx}) || rules[2].ID != fresh {
		t.Fatalf("active after deletion: %+v", rules)
	}
	after := during
	after.ID, after.Price, after.ReceivedAt = "after", 99, time.Now().UTC().Truncate(time.Microsecond)
	after.Revision = s.LiveRevision()
	again := after
	again.ID, again.Price = "again", 102 // same receipt, distinct ID
	forex := again
	forex.ID, forex.Symbol, forex.Minute = "forex", fx, seed.Minute.Add(-time.Hour)
	batch := []engine.LiveTick{seed, during, after, again, forex}
	appendLive(t, s, batch...)
	s = reopen(t, s)
	processLive(t, s, 10, 5)
	before := readAlerts(t, s, "other", nil)
	if len(before) != 3 || before[0].RuleID != shared || before[1].Symbol != btc || before[2].Symbol != fx {
		t.Fatalf("per-symbol latches: %+v", before)
	}
	for user, want := range map[string]engine.LiveTick{"old": during, "new": again} {
		got := readAlerts(t, s, user, nil)
		if len(got) != 1 || got[0].Values["condition.left"] != want.Price || got[0].TriggeredAt != want.ReceivedAt.Format("2006-01-02T15:04:05.000000Z") {
			t.Fatalf("%s lifetime: %+v", user, got)
		}
	}
	for _, user := range []string{"daily", "injected"} {
		if got := readAlerts(t, s, user, nil); len(got) != 0 {
			t.Fatalf("%s received live alerts: %+v", user, got)
		}
	}
	s = reopen(t, s)
	appendLive(t, s, batch...)
	processLive(t, s, 10, 0)
	if got := readAlerts(t, s, "other", nil); !reflect.DeepEqual(got, before) {
		t.Fatalf("retry changed alerts: %+v", got)
	}
	if got := readTicks(t, s, btc); len(got) != 0 {
		t.Fatalf("live entered eval history: %+v", got)
	}
}

func TestLiveCorrectionBoundaryIsPerSymbolAndDurable(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	subscribe(t, s, "user", gt, btc, fx)
	now := time.Now().UTC()
	base := now.Truncate(time.Minute).Add(-24 * time.Hour)
	tick := func(id, symbol string, offset int, price float64) engine.LiveTick {
		return engine.LiveTick{ID: id, Symbol: symbol, Price: price, ReceivedAt: now,
			Minute: base.Add(time.Duration(offset) * time.Minute), Revision: s.LiveRevision()}
	}
	// Both first WS prices are ordinary, even though BTC is ahead of FX
	// and both are well behind the receipt clock.
	appendLive(t, s, tick("btc", btc, 10, 99), tick("fx", fx, 0, 99))
	processLive(t, s, 2, 2)
	s = reopen(t, s)
	appendLive(t, s, tick("older", btc, 9, 110), tick("equal", btc, 10, 101),
		tick("fx-newer", fx, 1, 102), tick("newer", btc, 11, 99))
	processLive(t, s, 4, 4)
	s = reopen(t, s)
	appendLive(t, s, tick("previous", btc, 10, 111), tick("equal-again", btc, 11, 103))
	processLive(t, s, 2, 2)
	got := readAlerts(t, s, "user", nil)
	if len(got) != 3 || got[0].Symbol != btc || got[0].Values["condition.left"] != float64(101) ||
		got[1].Symbol != fx || got[1].Values["condition.left"] != float64(102) ||
		got[2].Symbol != btc || got[2].Values["condition.left"] != float64(103) {
		t.Fatalf("ordinary WS prices: %+v", got)
	}
	rows, err := s.pool.Query(t.Context(), liveCorrectionsSQL)
	if err != nil {
		t.Fatal(err)
	}
	corrections, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || !slices.Equal(corrections, []string{"older", "previous"}) {
		t.Fatalf("corrections: %v, %v", corrections, err)
	}
}

func TestLiveCorrectionsAndGapSurviveRestart(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	subscribe(t, s, "cross", cross, btc)
	subscribe(t, s, "threshold", gt, btc)
	now := time.Now().UTC()
	tick := func(id string, price float64, old, gap bool) engine.LiveTick {
		minute := now.Truncate(time.Minute)
		if old {
			minute = minute.Add(-time.Minute)
		}
		return engine.LiveTick{ID: id, Symbol: btc, Price: price, ReceivedAt: now, Minute: minute, Gap: gap, Revision: s.LiveRevision()}
	}
	appendLive(t, s,
		tick("seed", 99, false, false),
		tick("new-connection", 99, true, true),
		tick("resume", 101, false, false),
		tick("correction", 98, true, false),
		tick("still-true", 102, false, false),
		tick("gap", 103, false, true),
		tick("rearm", 99, false, false),
		tick("cross", 105, false, false))
	processLive(t, s, 2, 2)
	s = reopen(t, s)
	processLive(t, s, 1, 1)
	s = reopen(t, s)
	processLive(t, s, 1, 1)
	if got := snapshot(t, s, btc)[btc].Last; got == nil || got.Price != 101 {
		t.Fatalf("correction changed current price: %+v", got)
	}
	processLive(t, s, 3, 3)
	s = reopen(t, s)
	processLive(t, s, 10, 1)
	if got := readAlerts(t, s, "threshold", nil); len(got) != 2 || got[0].Values["condition.left"] != float64(101) || got[1].Values["condition.left"] != float64(105) {
		t.Fatalf("gap or correction rearmed threshold: %+v", got)
	}
	if got := readAlerts(t, s, "cross", nil); len(got) != 1 || got[0].Values["condition.left"] != float64(105) {
		t.Fatalf("unreliable crossing: %+v", got)
	}
	rows, err := s.pool.Query(t.Context(), liveCorrectionsSQL)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || !slices.Equal(got, []string{"new-connection", "correction"}) {
		t.Fatalf("corrections: %v, %v", got, err)
	}
}

func TestLiveRollbackAndConcurrentConsumers(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	subscribe(t, s, "user", gt, btc)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC()
	var ticks []engine.LiveTick
	for i, price := range []float64{101, 99, 102, 98, 105} {
		ticks = append(ticks, engine.LiveTick{ID: fmt.Sprint(i), Symbol: btc, Price: price, ReceivedAt: now,
			Minute: now.Truncate(time.Minute), Revision: s.LiveRevision()})
	}
	appendLive(t, s, ticks...)
	if _, err := s.pool.Exec(ctx, rejectSymbolBSQL); err != nil {
		t.Fatal(err)
	}
	apply := service.New(s).LiveBatch(ctx)
	n, err := s.ProcessLive(ctx, 3, func(tick engine.LiveTick, state *engine.StreamState, emit func(engine.Alert) error) error {
		return apply(tick, state, func(a engine.Alert) error {
			if tick.Price == 102 {
				a.Symbol = b
			}
			return emit(a)
		})
	})
	if n != 0 || err == nil {
		t.Fatalf("expected rollback: %d, %v", n, err)
	}
	if state := snapshot(t, s, btc)[btc]; state.Last != nil || state.Rules[0].Latched || len(readAlerts(t, s, "user", nil)) != 0 {
		t.Fatalf("rolled back state leaked: %+v", state)
	}

	results := make(chan error, 5)
	for range 5 {
		go func() {
			count, err := s.ProcessLive(ctx, 1, service.New(s).LiveBatch(ctx))
			if err == nil && count != 1 {
				err = fmt.Errorf("consumer count %d", count)
			}
			results <- err
		}()
	}
	for range 5 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	got := readAlerts(t, s, "user", nil)
	if len(got) != 3 || got[0].Values["condition.left"] != float64(101) || got[1].Values["condition.left"] != float64(102) || got[2].Values["condition.left"] != float64(105) {
		t.Fatalf("out-of-order consumption: %+v", got)
	}
	processLive(t, s, 10, 0)
}

//go:embed testdata/legacy_state.sql
var legacyStateSQL string

func TestLiveMigrationPreservesInjectedState(t *testing.T) {
	ctx := t.Context()
	pool := repotest.NewPool(t)
	if _, err := pool.Exec(ctx, schemaSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, legacyStateSQL); err != nil {
		t.Fatal(err)
	}
	s := testStore(t, pool)
	rules := active(t, s)
	if len(rules) != 1 || rules[0].CreatedAt.IsZero() {
		t.Fatalf("missing activation: %+v", rules)
	}
	s = reopen(t, s)
	if !reflect.DeepEqual(active(t, s), rules) {
		t.Fatal("rerunning migration changed activation")
	}
	if err := service.New(s).Submit(ctx, []engine.Tick{{Symbol: a, Timestamp: eventTime, Price: 102}}); err != nil {
		t.Fatal(err)
	}
	if got := readAlerts(t, s, "owner", nil); len(got) != 1 || got[0].ID != "first" {
		t.Fatalf("legacy latch or alert lost: %+v", got)
	}
	now := time.Now().UTC()
	appendLive(t, s, engine.LiveTick{ID: "first-live", Symbol: btc, Price: 102, ReceivedAt: now,
		Minute: now.Truncate(time.Minute), Revision: s.LiveRevision()})
	processLive(t, s, 1, 1)
	if got := readAlerts(t, s, "owner", nil); len(got) != 2 {
		t.Fatalf("mixed rule lost: %+v", got)
	}
}
