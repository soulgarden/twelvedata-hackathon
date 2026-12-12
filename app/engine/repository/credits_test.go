package repository

import (
	_ "embed"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
)

var (
	//go:embed testdata/expire_credits.sql
	expireCreditsSQL string

	//go:embed testdata/credit_minute.sql
	creditMinuteSQL string

	//go:embed testdata/future_credits.sql
	futureCreditsSQL string

	//go:embed testdata/read_credits.sql
	readCreditsSQL string
)

func TestCreditClockRollback(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	var future time.Time
	if err := s.pool.QueryRow(ctx, futureCreditsSQL, creditsPerMinute-1).Scan(&future); err != nil {
		t.Fatal(err)
	}
	check := func(wantUsed int, maximum time.Duration) {
		t.Helper()
		if wait, err := s.TakeCredit(ctx); err != nil || wait <= maximum-2*time.Minute || wait > maximum {
			t.Fatalf("reservation with a clock ten minutes behind: %v, %v", wait, err)
		}
		var minute time.Time
		var used int
		if err := s.pool.QueryRow(ctx, readCreditsSQL).Scan(&minute, &used); err != nil {
			t.Fatal(err)
		}
		if !minute.Equal(future) || used != wantUsed {
			t.Fatalf("budget moved to %v (%d), want %v (%d)", minute, used, future, wantUsed)
		}
	}
	// Leave the last reservation available only when the clock catches up.
	check(creditsPerMinute-1, 10*time.Minute)
	if err := s.BlockCredits(ctx); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	check(creditsPerMinute, 11*time.Minute)
	check(creditsPerMinute, 11*time.Minute)
	if _, err := s.pool.Exec(ctx, expireCreditsSQL); err != nil {
		t.Fatal(err)
	}
	if wait, err := s.TakeCredit(ctx); err != nil || wait != 0 {
		t.Fatalf("failed to resume after a genuine rollover: %v, %v", wait, err)
	}
}

func TestCreditsAcrossWorkersAndRestarts(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	minute := func(query string) time.Time {
		t.Helper()
		var value time.Time
		if err := s.pool.QueryRow(ctx, query).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	type result struct {
		wait time.Duration
		err  error
	}
	// Only compare counts in a single UTC minute. If the run straddles
	// a real boundary, start over in the new window.
	for range 2 {
		start := minute(expireCreditsSQL)
		const workers, requests = 8, 78
		results := make(chan result, workers*requests)
		for range workers {
			go func(store *Store) {
				for range requests {
					wait, err := store.TakeCredit(ctx)
					results <- result{wait, err}
				}
			}(New(s.pool))
		}
		reserved := 0
		for range workers * requests {
			r := <-results
			if r.err != nil || r.wait < 0 || r.wait > time.Minute {
				t.Fatalf("credit reservation: %v, %v", r.wait, r.err)
			}
			if r.wait == 0 {
				reserved++
			}
		}
		s = reopen(t, s)
		wait, err := s.TakeCredit(ctx)
		if !start.Equal(minute(creditMinuteSQL)) {
			continue
		}
		if err != nil || reserved != 610 || wait <= 0 || wait > time.Minute {
			t.Fatalf("reserved %d, after reopen: %v, %v", reserved, wait, err)
		}
		minute(expireCreditsSQL)
		if err := s.BlockCredits(ctx); err != nil {
			t.Fatal(err)
		}
		s = reopen(t, s)
		wait, err = s.TakeCredit(ctx)
		if !start.Equal(minute(creditMinuteSQL)) {
			continue
		}
		if err != nil || wait <= 0 || wait > time.Minute {
			t.Fatalf("429 after reopen: %v, %v", wait, err)
		}
		minute(expireCreditsSQL)
		if wait, err := s.TakeCredit(ctx); err != nil || wait != 0 {
			t.Fatalf("new minute: %v, %v", wait, err)
		}
		return
	}
	t.Fatal("credit test did not complete in a single minute")
}
