package repository

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
)

var (
	//go:embed testdata/read_ticks.sql
	readTicksSQL string

	//go:embed testdata/reject_symbol_b.sql
	rejectSymbolBSQL string
)

const (
	a         = "EVAL:A"
	b         = "EVAL:B"
	eventTime = "2026-12-12T12:00:00.123456789Z"
)

func testStore(t *testing.T, pool *pgxpool.Pool) *Store {
	t.Helper()
	s := New(pool)
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func create(t *testing.T, s *Store, user string, symbols ...string) engine.Rule {
	t.Helper()
	r := engine.Rule{
		Name:      "test",
		Symbols:   symbols,
		Condition: json.RawMessage(`{"left": {"price":{}}, "op":"gt", "right":{"value":9007199254740993}}`),
	}
	id, err := s.Create(t.Context(), user, r)
	if err != nil || id == "" {
		t.Fatalf("create: id %q, err %v", id, err)
	}
	r.ID = id
	return r
}

func snapshot(t *testing.T, s *Store, symbols ...string) map[string]*engine.StreamState {
	t.Helper()
	var got map[string]*engine.StreamState
	err := s.Process(t.Context(), symbols, func(states map[string]*engine.StreamState, _ func(engine.Alert) error) error {
		got = states
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func readAlerts(t *testing.T, s *Store, user string, since *time.Time) []engine.Alert {
	t.Helper()
	got, err := s.Alerts(t.Context(), user, since)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func readTicks(t *testing.T, s *Store, symbol string) []engine.Tick {
	t.Helper()
	rows, err := s.pool.Query(t.Context(), readTicksSQL, symbol)
	if err != nil {
		t.Fatal(err)
	}
	ticks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[engine.Tick])
	if err != nil {
		t.Fatal(err)
	}
	return ticks
}

func TestRuleOwnership(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	if got, err := s.List(ctx, "one"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("fresh list: %v, %v", got, err)
	}
	first := create(t, s, "one", b, a)
	second := create(t, s, "one", b, a)
	foreign := create(t, s, "two", a)
	if first.ID == second.ID || first.ID == foreign.ID || second.ID == foreign.ID {
		t.Fatal("duplicate rule ID")
	}
	if got, err := s.List(ctx, "one"); err != nil || !reflect.DeepEqual(got, []engine.Rule{first, second}) {
		t.Fatalf("original definitions: %v, %v", got, err)
	}
	if got, err := s.Get(ctx, "one", first.ID); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("get: %v, %v", got, err)
	}
	if err := s.Delete(ctx, "one", first.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"unknown", foreign.ID, first.ID} {
		if _, err := s.Get(ctx, "one", id); !errors.Is(err, engine.ErrNotFound) {
			t.Fatalf("get %s: %v", id, err)
		}
		if err := s.Delete(ctx, "one", id); !errors.Is(err, engine.ErrNotFound) {
			t.Fatalf("delete %s: %v", id, err)
		}
	}
	states := snapshot(t, s, a, a)
	want := []engine.ActiveRule{{Rule: second, UserID: "one"}, {Rule: foreign, UserID: "two"}}
	if len(states) != 1 || !reflect.DeepEqual(states[a].Rules, want) {
		t.Fatalf("active memberships: %v", states)
	}
}

func TestReopenPreservesTicksLatchesAndAlerts(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	seed := engine.Tick{Symbol: a, Price: -0.75, Timestamp: "2026-12-12T12:00:00.123456788Z"}
	err := s.Process(ctx, []string{a}, func(states map[string]*engine.StreamState, _ func(engine.Alert) error) error {
		states[a].Last = &seed
		states[a].Observations = []engine.Tick{seed}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	r := create(t, s, "one", b, a)
	other := create(t, s, "two", a)
	now := time.Date(2026, 12, 12, 12, 0, 0, 123456000, time.UTC)
	tick := engine.Tick{Symbol: a, Price: 101.5, Timestamp: eventTime}
	first := engine.Alert{UserID: "one", RuleID: r.ID, Symbol: a, DetectedAt: now, TriggeredAt: eventTime, Values: map[string]any{"condition.left": tick.Price}}
	tie := first
	tie.Symbol = b
	earlier := first
	earlier.DetectedAt = now.Add(-time.Microsecond)
	err = s.Process(ctx, []string{a, b}, func(states map[string]*engine.StreamState, emit func(engine.Alert) error) error {
		if !reflect.DeepEqual(states[a].Last, &seed) || states[b].Last != nil {
			t.Fatal("missing or misplaced unwatched tick")
		}
		states[a].Last = &tick
		states[a].Observations = []engine.Tick{{Symbol: a, Price: 99, Timestamp: eventTime}, tick}
		states[a].Rules[0].Latched = true
		for _, alert := range []engine.Alert{first, tie, earlier} {
			if err := emit(alert); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	before := readAlerts(t, s, "one", nil)
	want := []engine.Alert{earlier, first, tie}
	if len(before) != len(want) {
		t.Fatalf("alerts: %v", before)
	}
	ids := make(map[string]bool)
	for i, alert := range before {
		if alert.ID == "" || ids[alert.ID] {
			t.Fatalf("missing or duplicate alert ID: %q", alert.ID)
		}
		ids[alert.ID] = true
		want[i].ID = alert.ID
	}
	if !reflect.DeepEqual(before, want) {
		t.Fatalf("alert order or contents: %v", before)
	}

	cfg := s.pool.Config()
	s.pool.Close()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s = testStore(t, pool)
	states := snapshot(t, s, a, b)
	active := []engine.ActiveRule{{Rule: r, UserID: "one", Latched: true}, {Rule: other, UserID: "two"}}
	if !reflect.DeepEqual(states[a].Last, &tick) || !reflect.DeepEqual(states[a].Rules, active) ||
		len(states[b].Rules) != 1 || states[b].Rules[0].Latched {
		t.Fatalf("reopened state: A=%+v B=%+v", states[a], states[b])
	}
	history := []engine.Tick{seed, {Symbol: a, Price: 99, Timestamp: eventTime}, tick}
	if got := readTicks(t, s, a); !reflect.DeepEqual(got, history) {
		t.Fatalf("tick history changed: %v", got)
	}
	if err := s.Delete(ctx, "one", r.ID); err != nil {
		t.Fatal(err)
	}
	if got := readAlerts(t, s, "one", nil); !reflect.DeepEqual(got, before) {
		t.Fatalf("historical alerts changed: %v", got)
	}
	if got := readAlerts(t, s, "one", &now); !reflect.DeepEqual(got, before[1:]) {
		t.Fatalf("inclusive detection filter: %v", got)
	}
	if got := readAlerts(t, s, "two", nil); got == nil || len(got) != 0 {
		t.Fatalf("other user's alerts: %v", got)
	}
}

func TestProcessRollsBackFlushedAlerts(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	r := create(t, s, "one", a, b)
	if _, err := s.pool.Exec(t.Context(), rejectSymbolBSQL); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, s, a, b)
	for _, failure := range []string{"apply", "cancel", "flush", "final insert"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := s.Process(ctx, []string{a, b}, func(states map[string]*engine.StreamState, emit func(engine.Alert) error) error {
				for symbol, state := range states {
					state.Last = &engine.Tick{Symbol: symbol, Timestamp: eventTime}
					state.Observations = []engine.Tick{*state.Last}
					state.Rules[0].Latched = true
				}
				alert := engine.Alert{UserID: "one", RuleID: r.ID, Symbol: a, DetectedAt: time.Now(), TriggeredAt: eventTime, Values: map[string]any{}}
				for i := range 2 * alertBatchSize {
					if failure == "flush" && i == 2*alertBatchSize-1 {
						alert.Symbol = b
					}
					if err := emit(alert); err != nil {
						return err
					}
				}
				switch failure {
				case "apply":
					return engine.ErrInvalid
				case "cancel":
					cancel()
				case "final insert":
					alert.Symbol = b
					return emit(alert)
				}
				return nil
			})
			switch failure {
			case "apply":
				if !errors.Is(err, engine.ErrInvalid) {
					t.Fatalf("expected callback error, got %v", err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, got %v", err)
				}
			default:
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
					t.Fatalf("expected check violation, got %v", err)
				}
			}
			for _, symbol := range []string{a, b} {
				if got := readTicks(t, s, symbol); len(got) != 0 {
					t.Fatalf("history leaked: %v", got)
				}
			}
			if got := snapshot(t, s, a, b); !reflect.DeepEqual(got, before) {
				t.Fatalf("state leaked: %+v", got)
			}
			if got := readAlerts(t, s, "one", nil); len(got) != 0 {
				t.Fatalf("%d alerts leaked", len(got))
			}
		})
	}
}
