package repository

import (
	"context"
	_ "embed"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

//go:embed testdata/hold_rule_commit.sql
var holdRuleCommitSQL string

//go:embed testdata/legacy_live.sql
var legacyLiveSQL string

//go:embed testdata/legacy_future_tick.sql
var legacyFutureTickSQL string

func TestLegacyReceiptPrecedesEveryPostMigrationChange(t *testing.T) {
	pool := repotest.NewPool(t)
	ctx := t.Context()
	for _, query := range []string{schemaSQL, legacyLiveSQL, legacyFutureTickSQL} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	s := testStore(t, pool)
	if err := s.Delete(ctx, "user", "current"); err != nil {
		t.Fatal(err)
	}
	subscribe(t, s, "user", gt, btc)
	s = reopen(t, s)
	processLive(t, s, 1, 1)
	if got := readAlerts(t, s, "user", nil); len(got) != 1 || got[0].RuleID != "current" {
		t.Fatalf("legacy receipt assigned by a regressed wall clock: %+v", got)
	}
}

func TestLiveRevisionMigratesPendingReceipts(t *testing.T) {
	pool := repotest.NewPool(t)
	for _, query := range []string{schemaSQL, legacyLiveSQL} {
		if _, err := pool.Exec(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	s := testStore(t, pool)
	// Deliberately reuse a clock instant when the old rule was still active.
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	tick := engine.LiveTick{ID: "low", Symbol: btc, Price: 99, ReceivedAt: at, Minute: at, Revision: s.LiveRevision()}
	again := tick
	again.ID, again.Price = "high", 102
	appendLive(t, s, tick, again)
	s = reopen(t, s)
	processLive(t, s, 3, 3)
	alerts := readAlerts(t, s, "user", nil)
	if len(alerts) != 3 || alerts[0].RuleID != "current" || alerts[1].RuleID != "old" ||
		alerts[1].Values["condition.left"] != float64(101) || alerts[2].RuleID != "current" ||
		alerts[2].Values["condition.left"] != float64(102) {
		t.Fatalf("mixed legacy and revision batch: %+v", alerts)
	}
}

func duringCommit(t *testing.T, s *Store, change func(context.Context) error, receive func(context.Context)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	barrier, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = barrier.Rollback(ctx) }()
	if _, err := barrier.Exec(ctx, lockSchemaSQL); err != nil {
		t.Fatal(err)
	}
	before := s.LiveRevision()
	done := make(chan error, 1)
	go func() { done <- change(ctx) }()
	if err := waitForLocks(ctx, s, 1); err != nil {
		t.Fatal(err)
	}
	receive(ctx)
	if got := s.LiveRevision(); got != before {
		t.Fatalf("published uncommitted revision %d over %d", got, before)
	}
	if err := barrier.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := s.LiveRevision(); got != before+1 {
		t.Fatalf("revision after commit = %d, want %d", got, before+1)
	}
}

func TestLiveRevisionOrdersBlockedCommits(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	if s.LiveRevision() <= 0 {
		t.Fatal("empty database must have a non-legacy snapshot")
	}
	subscribe(t, s, "unrelated", gt, fx)
	if _, err := s.pool.Exec(ctx, holdRuleCommitSQL); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	tick := func(id, symbol string, price float64, received time.Time) engine.LiveTick {
		return engine.LiveTick{ID: id, Symbol: symbol, Price: price, ReceivedAt: received,
			Minute: at.Truncate(time.Minute).Add(-2 * time.Hour), Revision: s.LiveRevision()}
	}
	var queued []engine.LiveTick
	var ruleID string
	duringCommit(t, s, func(ctx context.Context) error {
		var err error
		ruleID, err = s.Create(ctx, "owner", engine.Rule{Name: "test", Symbols: []string{btc, a}, Condition: []byte(gt)})
		return err
	}, func(ctx context.Context) {
		// Neither the socket snapshot nor a ready inbox batch waits on rule I/O.
		at = time.Now().UTC().Truncate(time.Microsecond)
		appendLive(t, s, tick("seed", btc, 99, at), tick("other", fx, 101, at))
		n, err := s.ProcessLive(ctx, 2, service.New(s).LiveBatch(ctx))
		if err != nil || n != 2 {
			t.Fatalf("ready batch blocked by create: %d, %v", n, err)
		}
		queued = append(queued, tick("before", btc, 101, at))
	})
	if got := readAlerts(t, s, "unrelated", nil); len(got) != 1 {
		t.Fatalf("unrelated alert missing: %+v", got)
	}
	duringCommit(t, s, func(ctx context.Context) error {
		return s.Delete(ctx, "owner", ruleID)
	}, func(context.Context) {
		// Tied receipt times straddle creation. A later receipt with a
		// regressed clock still belongs to this rule until deletion commits.
		queued = append(queued, tick("during", btc, 102, at),
			tick("rearm", btc, 99, at), tick("rollback", btc, 103, at.Add(-time.Hour)))
	})
	queued = append(queued, tick("after-low", btc, 98, at), tick("after-high", btc, 104, at))
	// The writer drains only after deletion. The evaluator starts on a new pool.
	appendLive(t, s, queued...)
	committed := s.LiveRevision()
	s = reopen(t, s)
	if s.LiveRevision() != committed || len(snapshot(t, s, a)[a].Rules) != 0 {
		t.Fatal("restart changed revision or restored the mixed rule for EVAL")
	}
	processLive(t, s, 10, len(queued))
	got := readAlerts(t, s, "owner", nil)
	if len(got) != 2 || got[0].RuleID != ruleID || got[1].RuleID != ruleID ||
		got[0].Values["condition.left"] != float64(102) || got[1].Values["condition.left"] != float64(103) ||
		got[1].TriggeredAt != at.Add(-time.Hour).Format("2006-01-02T15:04:05.000000Z") {
		t.Fatalf("wrong rule lifetime or receipts: %+v", got)
	}
	s = reopen(t, s)
	appendLive(t, s, queued...)
	processLive(t, s, 10, 0)
	if !reflect.DeepEqual(got, readAlerts(t, s, "owner", nil)) {
		t.Fatal("replaying the same event IDs changed committed alerts")
	}
}

// lostReply completes a real transaction but loses the acknowledgement.
type lostReply struct {
	pgx.Tx
	rollback bool
}

func (tx lostReply) Commit(ctx context.Context) error {
	finish := tx.Tx.Commit
	if tx.rollback {
		finish = tx.Rollback
	}
	if err := finish(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	return ctx.Err()
}

func TestLiveRevisionResolvesLostCommitReply(t *testing.T) {
	s := testStore(t, repotest.NewPool(t))
	ctx := t.Context()
	initial := s.LiveRevision()
	for _, rollback := range []bool{true, false} {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var next int64
		if err := tx.QueryRow(ctx, advanceRevisionSQL).Scan(&next); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		request, cancel := context.WithCancel(ctx)
		cancel()
		if err := s.commitRule(request, lostReply{tx, rollback}, next); !errors.Is(err, context.Canceled) {
			t.Fatalf("lost response: %v", err)
		}
		want := initial
		if !rollback {
			want = initial + 1
		}
		if got := s.LiveRevision(); got != want {
			t.Fatalf("rollback %v: revision %d, want %d", rollback, got, want)
		}
	}
	s.publishRevision(initial) // A late reply cannot regress the snapshot.
	if s.LiveRevision() != initial+1 {
		t.Fatal("late commit response moved the revision backwards")
	}
}
