package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository/repotest"
)

func TestLocalEngine(t *testing.T) {
	if os.Getenv("ENGINE_SMOKE") != "1" {
		t.Skip("run make check-local to test bin/engine")
	}
	dsn := isolatedDatabaseURL(t)
	cmd, addr := startEngine(t, dsn, "127.0.0.1:0")
	base := "http://" + addr
	runOrganizerChecks(t, base)

	client := &http.Client{Timeout: 5 * time.Second}
	request := func(method, path, body string, status int, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != status {
			t.Fatalf("%s %s: got %s, want %d", method, path, resp.Status, status)
		}
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	symbol := "EVAL:" + rand.Text()
	tick := func(price int, timestamp string) {
		t.Helper()
		var result api.TicksAccepted
		body := fmt.Sprintf(`{"ticks":[{"symbol":%q,"price":%d,"timestamp":%q}]}`, symbol, price, timestamp)
		request("POST", "/eval/ticks", body, 200, &result)
		if result.Accepted != 1 {
			t.Fatalf("accepted %d ticks, want 1", result.Accepted)
		}
	}
	alerts := func() []api.Alert {
		t.Helper()
		var result api.AlertList
		request("GET", "/users/restart/alerts", "", 200, &result)
		return result.Alerts
	}

	tick(99, "2026-12-12T15:00:00.120Z")
	var created api.RuleCreated
	body := fmt.Sprintf(`{"name":"restart","symbols":[%q],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}}`, symbol)
	request("POST", "/users/restart/rules", body, 201, &created)
	if created.RuleId == "" || len(alerts()) != 0 {
		t.Fatal("expected an active rule and no alert before crossing")
	}
	killEngine(t, cmd)

	cmd, _ = startEngine(t, dsn, addr)
	const crossed = "2026-12-12T15:00:00.480Z"
	tick(101, crossed)
	before := alerts()
	if len(before) != 1 || before[0].AlertId == "" || before[0].RuleId != created.RuleId ||
		before[0].Symbol != symbol || before[0].TriggeredAt != crossed || before[0].DetectedAt == "" {
		t.Fatalf("expected one crossing at %s, got %+v", crossed, before)
	}
	killEngine(t, cmd)

	cmd, _ = startEngine(t, dsn, addr)
	if got := alerts(); !reflect.DeepEqual(got, before) {
		t.Fatalf("alerts changed after restart: %+v -> %+v", before, got)
	}
	tick(102, "2026-12-12T15:00:00.600Z")
	if got := alerts(); !reflect.DeepEqual(got, before) {
		t.Fatalf("alerts changed without another crossing: %+v -> %+v", before, got)
	}
	var rules api.RuleList
	request("GET", "/users/restart/rules", "", 200, &rules)
	if len(rules.Rules) != 1 || rules.Rules[0].RuleId != created.RuleId {
		t.Fatal("rule did not survive second restart")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("graceful shutdown failed: %v", err)
	}
}

func isolatedDatabaseURL(t *testing.T) string {
	t.Helper()
	db, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	if err != nil || db.Hostname() != "127.0.0.1" {
		t.Fatal("expected a local TEST_DATABASE_URL")
	}
	pool := repotest.NewPool(t)
	schema := pool.Config().ConnConfig.RuntimeParams["search_path"]
	if !strings.HasPrefix(schema, "engine_test_") {
		t.Fatal("missing temporary schema")
	}
	q := db.Query()
	q.Set("search_path", schema)
	db.RawQuery = q.Encode()
	return db.String()
}

func startEngine(t *testing.T, dsn, addr string) (*exec.Cmd, string) {
	t.Helper()
	return startEngineWith(t, 45*time.Second, addr, []string{"DATABASE_URL=" + dsn}, io.Discard)
}

// startEngineWith runs bin/engine with only env and HTTP_ADDR. A zero lifetime
// keeps it until the test ends. Its log lines go to sink.
func startEngineWith(t *testing.T, lifetime time.Duration, addr string, env []string, sink io.Writer) (*exec.Cmd, string) {
	t.Helper()
	ctx, cancel := t.Context(), context.CancelFunc(func() {})
	if lifetime > 0 {
		ctx, cancel = context.WithTimeout(ctx, lifetime)
	}
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "./bin/engine", "serve")
	cmd.Env = append(slices.Clone(env), "HTTP_ADDR="+addr)
	// Own the pipe so cmd.Wait cannot close its read end during the drain.
	logs, stderr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	cmd.Stderr = stderr
	err = cmd.Start()
	_ = stderr.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	// Let the kernel select a port. Use only the listener reported by this child.
	scanner := bufio.NewScanner(logs)
	for scanner.Scan() {
		_, _ = fmt.Fprintln(sink, scanner.Text())
		_, fields, found := strings.Cut(scanner.Text(), "engine listening")
		if !found {
			continue
		}
		bound, ok := strings.CutPrefix(fields, " address=")
		if !ok {
			t.Fatal("engine listening log is missing the address field")
		}
		listener, err := netip.ParseAddrPort(bound)
		if err != nil || listener.Port() == 0 || listener.Addr().String() != "127.0.0.1" ||
			(addr != "127.0.0.1:0" && addr != bound) {
			t.Fatalf("unexpected engine listener, requested %s", addr)
		}
		go func() { _, _ = io.Copy(sink, logs) }()
		return cmd, bound
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read engine startup log: %v", err)
	}
	t.Fatalf("engine stopped before reporting its listener on %s", addr)
	return nil, ""
}

func killEngine(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("expected SIGKILL, got %v", err)
	}
}

func runOrganizerChecks(t *testing.T, base string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	eval := exec.CommandContext(ctx, "python3", "-B", "-c", `
import json, sys, run_evals
with open("public_cases.json") as f:
    cases = json.load(f)
report, _ = run_evals.run(sys.argv[1], cases, only=("validation", "crud"))
summary = report.summary()
print(summary["sections"])
sys.exit(0 if summary["all_passed"] and set(summary["sections"]) == {"reachability", "validation", "crud"} else 1)
`, base)
	eval.Dir = os.Getenv("EVAL_DIR")
	eval.Env = []string{"NO_PROXY=*"}
	output, err := eval.CombinedOutput()
	t.Logf("organizer checks:\n%s", output)
	if err != nil {
		t.Fatalf("local organizer checks failed: %v", err)
	}
}
