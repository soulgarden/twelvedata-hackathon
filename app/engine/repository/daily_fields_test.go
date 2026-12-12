package repository

import (
	"context"
	_ "embed"
	"reflect"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
)

//go:embed testdata/legacy_daily.sql
var legacyDailySQL string

//go:embed testdata/reject_daily_commit.sql
var rejectDailyCommitSQL string

const (
	fieldRule  = `{"left":{"field":"earnings.earnings.0.eps_actual"},"op":"crosses_below","right":{"field":"earnings.earnings.0.eps_estimate"}}`
	fieldLeft  = "condition.left"
	fieldRight = "condition.right"
)

func dailyFieldStore(t *testing.T) (*Store, string) {
	t.Helper()
	s := testStore(t, repotest.NewPool(t))
	id := subscribe(t, s, "owner", fieldRule, btc, fx)
	if _, err := s.pool.Exec(t.Context(), setActivationSQL, id, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	return s, id
}

func fieldCheck(day int, previous string, matched bool, fields map[string]float64) engine.DailyCheck {
	at := time.Date(2020, 1, day, 0, 0, 0, 0, time.UTC)
	check := engine.DailyCheck{
		Date: at.Format(time.DateOnly), ClosedAt: at, PreviousDate: previous, Fields: fields, Matched: matched,
	}
	if matched {
		check.Values = map[string]any{fieldLeft: fields[fieldLeft], fieldRight: fields[fieldRight]}
	}
	return check
}

func TestDailyFieldsReplacePreviousPair(t *testing.T) {
	s, id := dailyFieldStore(t)
	ctx := t.Context()
	first := fieldCheck(2, "", false, map[string]float64{fieldLeft: 5, fieldRight: 0})
	if err := s.SaveDaily(ctx, id, btc, []engine.DailyCheck{first}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	rule := active(t, s)[0]
	if rule.DailyDates[btc] != first.Date || !reflect.DeepEqual(rule.DailyFields, map[string]map[string]float64{btc: first.Fields}) {
		t.Fatalf("unmatched close lost a zero or changed another symbol: %+v", rule)
	}
	second := fieldCheck(3, first.Date, true, map[string]float64{fieldLeft: 5, fieldRight: 6})
	partial := fieldCheck(4, second.Date, false, map[string]float64{fieldRight: 5})
	future := fieldCheck(5, partial.Date, false, first.Fields)
	future.ClosedAt = time.Now().Add(time.Hour)
	if err := s.SaveDaily(ctx, id, btc, []engine.DailyCheck{future, partial, second}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDaily(ctx, id, fx, []engine.DailyCheck{first}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	rule = active(t, s)[0]
	if rule.DailyDates[btc] != partial.Date || !reflect.DeepEqual(rule.DailyFields, map[string]map[string]float64{btc: partial.Fields, fx: first.Fields}) {
		t.Fatalf("partial pair retained stale data: %+v", rule)
	}
	missing := fieldCheck(5, partial.Date, false, map[string]float64{})
	if err := s.SaveDaily(ctx, id, btc, []engine.DailyCheck{missing}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	rule = active(t, s)[0]
	if rule.DailyDates[btc] != missing.Date || !reflect.DeepEqual(rule.DailyFields[btc], missing.Fields) {
		t.Fatalf("confirmed absence lost on restart: %+v", rule)
	}
	if got := readAlerts(t, s, "owner", nil); len(got) != 1 || !reflect.DeepEqual(got[0].Values, second.Values) {
		t.Fatalf("wrong alert snapshot: %+v", got)
	}
}

func TestDailyFieldsRejectStaleBatchAndRetryCommit(t *testing.T) {
	s, id := dailyFieldStore(t)
	ctx := t.Context()
	first := fieldCheck(2, "", false, map[string]float64{fieldLeft: 5, fieldRight: 5})
	if err := s.SaveDaily(ctx, id, btc, []engine.DailyCheck{first}); err != nil {
		t.Fatal(err)
	}
	before := active(t, s)
	// Another poll computed day 3 against different values for day 2.
	stale := fieldCheck(2, "", false, map[string]float64{fieldLeft: 3, fieldRight: 5})
	next := fieldCheck(3, stale.Date, false, map[string]float64{fieldLeft: 4, fieldRight: 5})
	for _, batch := range [][]engine.DailyCheck{
		{stale, next},
		{fieldCheck(3, "", true, next.Fields)},
	} {
		if err := s.SaveDaily(ctx, id, btc, batch); err != nil {
			t.Fatal(err)
		}
		if got := active(t, s); !reflect.DeepEqual(got, before) || len(readAlerts(t, s, "owner", nil)) != 0 {
			t.Fatalf("accepted stale field check: %+v", got)
		}
	}
	if _, err := s.pool.Exec(ctx, rejectDailyCommitSQL); err != nil {
		t.Fatal(err)
	}
	retry := []engine.DailyCheck{fieldCheck(3, first.Date, true, next.Fields)}
	if err := s.SaveDaily(ctx, id, btc, retry); err == nil {
		t.Fatal("expected deferred commit failure")
	}
	s = reopen(t, s)
	if !reflect.DeepEqual(active(t, s), before) || len(readAlerts(t, s, "owner", nil)) != 0 {
		t.Fatal("failed commit changed daily state or alerts")
	}
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.SaveDaily(ctx, id, btc, retry) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	s = reopen(t, s)
	rule := active(t, s)[0]
	if rule.DailyDates[btc] != next.Date || !reflect.DeepEqual(rule.DailyFields[btc], next.Fields) || len(readAlerts(t, s, "owner", nil)) != 1 {
		t.Fatalf("concurrent retry lost or duplicated a firing: %+v", rule)
	}
}

func TestDailyFieldsWaitForDeletion(t *testing.T) {
	s, id := dailyFieldStore(t)
	if _, err := s.pool.Exec(t.Context(), holdRuleCommitSQL); err != nil {
		t.Fatal(err)
	}
	check := fieldCheck(2, "", true, map[string]float64{fieldLeft: 4, fieldRight: 5})
	done := make(chan error, 1)
	duringCommit(t, s, func(ctx context.Context) error {
		return s.Delete(ctx, "owner", id)
	}, func(ctx context.Context) {
		go func() { done <- s.SaveDaily(t.Context(), id, btc, []engine.DailyCheck{check}) }()
		if err := waitForLocks(ctx, s, 2); err != nil {
			t.Fatal(err)
		}
	})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(active(t, s)) != 0 || len(readAlerts(t, s, "owner", nil)) != 0 {
		t.Fatal("a pending daily check fired after deletion")
	}
}

func TestDailyFieldsMigrateExistingCursor(t *testing.T) {
	pool := repotest.NewPool(t)
	for _, query := range []string{schemaSQL, legacyDailySQL} {
		if _, err := pool.Exec(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	s := testStore(t, pool)
	rule := active(t, s)[0]
	if rule.DailyDates[btc] != "2020-01-02" || len(rule.DailyFields) != 0 {
		t.Fatalf("migration changed existing state: %+v", rule)
	}
	next := engine.DailyCheck{Date: "2020-01-03", ClosedAt: time.Date(2020, 1, 3, 0, 0, 0, 0, time.UTC), Matched: true}
	if err := s.SaveDaily(t.Context(), rule.ID, btc, []engine.DailyCheck{next}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	rule = active(t, s)[0]
	if rule.DailyDates[btc] != next.Date || len(rule.DailyFields) != 0 || len(readAlerts(t, s, "owner", nil)) != 0 {
		t.Fatalf("legacy latch, cursor or NULL fields changed: %+v", rule)
	}
}
