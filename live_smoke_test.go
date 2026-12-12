package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// An inherited environment (including a developer's API key) must never opt in.
var liveLevels = flag.Bool("live-levels", false, "run the organizer checks with live Twelve Data feeds")

func TestLiveLevels(t *testing.T) {
	if !*liveLevels {
		t.Skip("run make check-live-levels to use live market data")
	}
	only := os.Getenv("LIVE_ONLY")
	var levels []string
	switch only {
	case "validation,crud,daily,stream":
		levels = []string{"Level 1 (Daily data): pass", "Level 2 (Stream): pass"}
	case "daily", "stream":
		// The runner scores L1/L2 only with validation and CRUD.
		levels = []string{"\n  " + only + " "}
	default:
		t.Fatal("LIVE_ONLY must be validation,crud,daily,stream, daily or stream")
	}
	key := strings.TrimSpace(os.Getenv("TWELVEDATA_API_KEY"))
	if path := os.Getenv("TWELVEDATA_API_KEY_FILE"); path != "" {
		if key != "" {
			t.Fatal("set only one of TWELVEDATA_API_KEY and TWELVEDATA_API_KEY_FILE")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal("cannot read TWELVEDATA_API_KEY_FILE")
		}
		key = strings.TrimSpace(string(data))
	}
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		t.Fatal("provide a single API key via TWELVEDATA_API_KEY or TWELVEDATA_API_KEY_FILE")
	}
	dir := os.Getenv("EVAL_DIR")
	if dir == "" {
		t.Fatal("set EVAL_DIR to the organizer evals directory")
	}
	dsn := isolatedDatabaseURL(t)
	env := []string{"DATABASE_URL=" + dsn, "TWELVEDATA_API_KEY=" + key}
	cmd, addr := startEngineWith(t, 0, "127.0.0.1:0", env, io.Discard)
	state := filepath.Join(t.TempDir(), "state.json")
	run := func(timeout time.Duration, want []string, args ...string) {
		t.Helper()
		// runEvals gives Python a clean environment. Never forward engine logs.
		out, err := runEvals(t.Context(), timeout, dir, "http://"+addr, args...)
		t.Logf("organizer %s (%s)\n%s", args[0], exitStatus(err), strings.ReplaceAll(out, key, "[redacted]"))
		checkRunner(t, out, err, want) // Nonfatal so failed cases still exercise recovery.
	}
	run(10*time.Minute, levels, "--only", only, "--save-state", state)
	if only == "daily" {
		return
	}
	if info, err := os.Stat(state); err != nil || info.Size() == 0 {
		t.Fatal("cannot check restart without saved stream state")
	}
	db, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal("cannot connect to the isolated restart database")
	}
	defer func() { _ = db.Close(context.Background()) }()

	killed := time.Now()
	killEngine(t, cmd)
	before := snapshotLive(t, db)
	relaunched := time.Now()
	_, _ = startEngineWith(t, 0, addr, env, io.Discard)

	// R03 waits 30 seconds before creating a new rule. Observe the old
	// subscriptions independently while the unmodified runner starts immediately.
	var observer sync.WaitGroup
	observer.Go(func() { before.checkRecovery(t, db, killed, relaunched) })
	run(4*time.Minute, []string{"Level 3 (Restart): pass"}, "--after-restart", state)
	observer.Wait()

	after := snapshotLive(t, db)
	for _, alert := range before.alerts {
		if !slices.Contains(after.alerts, alert) {
			t.Fatal("a committed alert disappeared or changed across restart")
		}
	}
	t.Logf("L3 preserved %d committed alerts including IDs and timestamps", len(before.alerts))
}

var (
	//go:embed testdata/live_snapshot.sql
	liveSnapshotSQL string

	//go:embed testdata/live_recovery.sql
	liveRecoverySQL string
)

type liveSnapshot struct {
	sequence, revision int64
	symbols, alerts    []string
}

func snapshotLive(t *testing.T, db *pgx.Conn) liveSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var s liveSnapshot
	if err := db.QueryRow(ctx, liveSnapshotSQL).Scan(&s.sequence, &s.revision, &s.symbols, &s.alerts); err != nil {
		t.Fatal("cannot read the live restart snapshot")
	}
	return s
}

func (s liveSnapshot) checkRecovery(t *testing.T, db *pgx.Conn, killed, relaunched time.Time) {
	if len(s.symbols) == 0 {
		t.Error("L3 recovery unverified: no old subscription had a processed price")
		return
	}
	const limit = 30 * time.Second
	ctx, cancel := context.WithDeadline(t.Context(), killed.Add(limit))
	defer cancel()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		var symbol string
		var ns int64
		err := db.QueryRow(ctx, liveRecoverySQL, s.sequence, relaunched.UnixNano(), s.revision, s.symbols).Scan(&symbol, &ns)
		observed := time.Since(killed)
		if observed >= limit || ctx.Err() != nil {
			t.Error("L3 recovery unverified: no new ordinary WS tick committed on an old subscription in <30s from SIGKILL")
			return
		}
		if err == nil {
			received := time.Unix(0, ns).Sub(killed)
			t.Logf("L3 %s from SIGKILL: WS receipt %s, processing commit observed %s", symbol, received, observed)
			if received < 0 || received >= limit {
				t.Error("WS receipt outside the recovery window")
			}
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Error("cannot observe live processing after restart")
			return
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			t.Error("L3 recovery unverified: timed out waiting for a committed WS tick on an old subscription")
			return
		}
	}
}
