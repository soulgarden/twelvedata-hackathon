package repository

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
)

// Wait for an actual overlap, independent of scheduler and connection startup.
func waitForLocks(ctx context.Context, s *Store, count int) error {
	check := time.NewTicker(10 * time.Millisecond)
	defer check.Stop()
	for {
		var n int
		err := s.pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks JOIN pg_stat_activity USING (pid)
			WHERE application_name = current_schema() AND locktype = 'advisory' AND NOT granted`).Scan(&n)
		if err != nil {
			return err
		}
		if n == count {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %d lock waiters, got %d: %w", count, n, ctx.Err())
		case <-check.C:
		}
	}
}

func TestBatchSerializesRuleChangesAndSupportsCancellation(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := create(t, s, "one", b, a)
	created := make(chan error, 1)
	deleted := make(chan error, 1)
	aborted := make(chan error, 1)
	detection := time.Now().UTC().Truncate(time.Microsecond)

	err := s.Process(ctx, []string{a, b}, func(states map[string]*engine.StreamState, emit func(engine.Alert) error) error {
		for _, symbol := range []string{a, b} {
			state := states[symbol]
			if len(state.Rules) != 1 || state.Rules[0].ID != r.ID {
				return fmt.Errorf("unexpected rules for %s: %v", symbol, state.Rules)
			}
			state.Rules[0].Latched = true
		}
		for i := range alertBatchSize + 1 {
			alert := engine.Alert{
				UserID: "one", RuleID: r.ID, Symbol: r.Symbols[i%2],
				TriggeredAt: eventTime, DetectedAt: detection, Values: map[string]any{"position": i},
			}
			if err := emit(alert); err != nil {
				return err
			}
		}

		// At least one COPY has finished, but another reader must see none of it.
		got, err := s.Alerts(ctx, "one", nil)
		if err != nil || len(got) > 0 {
			return fmt.Errorf("uncommitted read: %d alerts, %v", len(got), err)
		}
		// An unrelated symbol can still commit.
		err = s.Process(ctx, []string{"EVAL:C"}, func(states map[string]*engine.StreamState, _ func(engine.Alert) error) error {
			states["EVAL:C"].Last = &engine.Tick{Symbol: "EVAL:C", Price: 3, Timestamp: eventTime}
			return nil
		})
		if err != nil {
			return err
		}

		go func() {
			_, err := s.Create(ctx, "two", r)
			created <- err
		}()
		go func() { deleted <- s.Delete(ctx, "one", r.ID) }()
		request, abort := context.WithCancel(ctx)
		defer abort()
		go func() {
			aborted <- s.Process(request, []string{b}, func(map[string]*engine.StreamState, func(engine.Alert) error) error {
				return errors.New("a blocked callback ran")
			})
		}()
		if err := waitForLocks(ctx, s, 3); err != nil {
			return err
		}
		abort()
		if err := <-aborted; !errors.Is(err, context.Canceled) {
			return fmt.Errorf("waiting request: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-created; err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}

	got := readAlerts(t, s, "one", nil)
	if len(got) != alertBatchSize+1 {
		t.Fatalf("committed %d alerts", len(got))
	}
	for i, alert := range got {
		if alert.Values["position"] != float64(i) || alert.RuleID != r.ID || alert.Symbol != r.Symbols[i%2] {
			t.Fatalf("write order at %d: %+v", i, alert)
		}
	}
	after := snapshot(t, s, b, a, "EVAL:C")
	for _, symbol := range []string{a, b} {
		rules := after[symbol].Rules
		if len(rules) != 1 || rules[0].UserID != "two" || rules[0].Latched {
			t.Fatalf("wrong membership for %s: %v", symbol, rules)
		}
	}
	if last := after["EVAL:C"].Last; last == nil || last.Price != 3 {
		t.Fatalf("disjoint write lost: %v", last)
	}
}

func TestOverlappingBatchesLoadOnlyCommittedState(t *testing.T) {
	for _, order := range [][]string{{a, b}, {b, a}} {
		t.Run(order[0]+" first", func(t *testing.T) {
			s := testStore(t, repotest.NewPool(t))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			create(t, s, "one", a, b)
			first, second := order[0], order[1]
			x := engine.Tick{Symbol: first, Price: 101, Timestamp: "2026-12-12T12:00:01Z"}
			y := engine.Tick{Symbol: second, Price: 102, Timestamp: "2026-12-12T12:00:02Z"}
			done := make(chan error, 1)
			err := s.Process(ctx, order, func(states map[string]*engine.StreamState, _ func(engine.Alert) error) error {
				states[first].Last = &x
				states[first].Rules[0].Latched = true
				go func() {
					done <- s.Process(ctx, []string{second, first}, func(next map[string]*engine.StreamState, _ func(engine.Alert) error) error {
						if !reflect.DeepEqual(next[first].Last, &x) || !reflect.DeepEqual(next[second].Last, &y) ||
							!next[first].Rules[0].Latched || !next[second].Rules[0].Latched {
							return errors.New("stale or split batch")
						}
						// Rearm both symbols after observing the committed latches.
						next[first].Rules[0].Latched = false
						next[second].Rules[0].Latched = false
						return nil
					})
				}()
				if err := waitForLocks(ctx, s, 1); err != nil {
					return err
				}
				states[second].Last = &y
				states[second].Rules[0].Latched = true
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			after := snapshot(t, s, order...)
			if after[first].Rules[0].Latched || after[second].Rules[0].Latched {
				t.Fatal("lost the second transaction's rearm")
			}
		})
	}
}
