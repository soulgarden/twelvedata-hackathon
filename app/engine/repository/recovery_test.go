package repository

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
)

// Pause the child after the daily rule commits, before sending the
// activation UPDATE to PostgreSQL. No changes to the production code path.
type pauseActivation struct{}

func (pauseActivation) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if q.SQL == activateRulesSQL && q.Args[2] != nil {
		fmt.Println("committed")
		<-ctx.Done()
	}
	return ctx
}

func (pauseActivation) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPendingActivationAndInboxAfterSIGKILL(t *testing.T) {
	const childSchema = "ENGINE_TEST_CRASH_SCHEMA"
	if schema := os.Getenv(childSchema); schema != "" {
		cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
		if err != nil || !strings.HasPrefix(schema, "engine_test_") {
			t.Fatal("expected an isolated child schema")
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
		cfg.ConnConfig.Tracer = pauseActivation{}
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal("open child pool")
		}
		defer pool.Close()
		s := testStore(t, pool)
		subscribe(t, s, "pending", daily, fx)
		t.Fatal("expected to stop before activation")
	}

	s := testStore(t, repotest.NewPool(t))
	now := time.Now().UTC()
	tick := func(id string, price float64) engine.LiveTick {
		return engine.LiveTick{ID: id, Symbol: btc, Price: price, ReceivedAt: now,
			Minute: now.Truncate(time.Minute), Revision: s.LiveRevision()}
	}
	seed := tick("seed", 99)
	id := subscribe(t, s, "stream", cross, btc)
	crossing := tick("crossing", 101)
	if err := s.Delete(t.Context(), "stream", id); err != nil {
		t.Fatal(err)
	}
	appendLive(t, s, seed, crossing, tick("after-low", 99), tick("after-high", 102))
	schema := s.pool.Config().ConnConfig.RuntimeParams["search_path"]
	s.pool.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPendingActivationAndInboxAfterSIGKILL$")
	cmd.Env = []string{childSchema + "=" + schema, "TEST_DATABASE_URL=" + os.Getenv("TEST_DATABASE_URL")}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || ready != "committed\n" {
		cancel()
		_ = cmd.Wait()
		t.Fatalf("child did not reach activation: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected SIGKILL, got %v", err)
	}
	restarted := time.Now().UTC()
	s = reopen(t, s)
	rules := active(t, s)
	if len(rules) != 1 || rules[0].CreatedAt.Before(restarted) {
		t.Fatalf("unconfirmed activation after crash: %+v", rules)
	}
	processLive(t, s, 4, 4)
	if got := readAlerts(t, s, "stream", nil); len(got) != 1 || got[0].RuleID != id || got[0].Values["condition.left"] != float64(101) {
		t.Fatalf("recovered crossing: %+v", got)
	}
}
