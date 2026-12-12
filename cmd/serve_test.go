package cmd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestServeRejectsMissingAndInvalidDatabaseURL(t *testing.T) {
	t.Setenv(apiKeyEnv, "DO-NOT-LOG")
	t.Setenv(restURLEnv, "")
	t.Setenv(wsURLEnv, "")
	for _, dsn := range []string{"", "postgres://user:DO-NOT-LOG@127.0.0.1:invalid/db"} {
		t.Setenv("DATABASE_URL", dsn)
		if err := serve(t.Context()); err == nil || strings.Contains(err.Error(), "DO-NOT-LOG") {
			t.Fatal("expected a safe configuration error")
		}
	}
}

func TestRunHTTPGracefulShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runHTTP(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cancel() // Shutdown starts while the response is still in flight.
			select {
			case <-r.Context().Done():
				w.WriteHeader(http.StatusNoContent)
			case <-time.After(2 * time.Second):
				t.Error("request context was not canceled")
			}
		}))
	}()
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	closeErr := resp.Body.Close()
	if err != nil || closeErr != nil || resp.StatusCode != 204 {
		t.Fatalf("incomplete response: %s %v %v", resp.Status, err, closeErr)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP server did not stop")
	}
}

func TestServeRejectsInvalidAPIKey(t *testing.T) {
	t.Setenv(databaseURLEnv, "postgres://127.0.0.1:invalid/db")
	t.Setenv(restURLEnv, "")
	t.Setenv(wsURLEnv, "")
	for _, key := range []string{"", " \t", "DO-NOT\rLOG", "DO-NOT\nLOG"} {
		t.Setenv(apiKeyEnv, key)
		if err := serve(t.Context()); err == nil || err.Error() != invalidAPIKeyMessage {
			t.Fatal("expected a safe API key error before database setup")
		}
	}
}

func TestMarketConfig(t *testing.T) {
	t.Setenv(apiKeyEnv, "")
	if err := os.Unsetenv(apiKeyEnv); err != nil {
		t.Fatal(err)
	}
	const (
		rest    = "http://127.0.0.1:8080"
		ws      = "ws://127.0.0.1:8081/v1/quotes/price"
		testKey = "synthetic-local"
		key     = "DO-NOT-LOG"
	)
	for _, tc := range []struct {
		name, key, rest, ws string
		valid               bool
	}{
		{"offline", "", "", "", true},
		{"no test key", "", rest, ws, false},
		{"public endpoints", key, "", "", true},
		{"local pair", testKey, rest, ws, true},
		{"test key without overrides", testKey, "", "", false},
		{"trimmed key", " " + key + "\n", "", "", true},
		{"private key on loopback", key, rest, ws, false},
		{"missing REST", testKey, "", ws, false},
		{"missing socket", testKey, rest, "", false},
		{"remote REST", testKey, "https://example.org", ws, false},
		{"remote socket", testKey, rest, "ws://example.org:8081/v1/quotes/price", false},
		{"authority confusion", testKey, rest + "@example.org", ws, false},
		{"credentials", testKey, "http://user:DO-NOT-LOG@127.0.0.1:8080", ws, false},
		{"query", testKey, rest, ws + "?key=DO-NOT-LOG", false},
		{"fragment", testKey, rest + "#", ws, false},
		{"wrong path", testKey, rest, ws + "/", false},
		{"no port", testKey, "http://127.0.0.1", ws, false},
		{"zero port", testKey, "http://127.0.0.1:0", ws, false},
		{"overflow port", testKey, "http://127.0.0.1:65536", ws, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.key != "" {
				t.Setenv(apiKeyEnv, tc.key)
			}
			t.Setenv("TWELVEDATA_REST_URL", tc.rest)
			t.Setenv("TWELVEDATA_WS_URL", tc.ws)
			cfg, err := loadMarketConfig()
			if !tc.valid {
				if err == nil || err.Error() != invalidMarketConfigMessage || cfg != (marketConfig{}) {
					t.Fatal("expected a safe configuration error")
				}
				return
			}
			if err != nil || cfg.key != strings.TrimSpace(tc.key) || cfg.restURL != tc.rest || cfg.wsURL != tc.ws {
				t.Fatal("unexpected market configuration")
			}
		})
	}
}

func TestRunTasksShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	started := make(chan struct{})
	flushed := make(chan struct{})
	daily := func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	stream := func(ctx context.Context) error {
		<-ctx.Done()
		close(flushed)
		return nil
	}
	api := func(ctx context.Context) error {
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
		return nil
	}
	if err := runTasks(ctx, task{"daily", daily}, task{"stream", stream}, task{"HTTP", api}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("HTTP did not start while the daily job was blocked")
	}
	select {
	case <-flushed:
	default:
		t.Fatal("returned before stream flush")
	}
}

func TestRunTasksFailureCancelsSiblingsAndHidesDetails(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	worker := func(ctx context.Context) error {
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}
	broken := func(context.Context) error {
		return errors.New("https://example.org?apikey=DO-NOT-LOG")
	}
	err := runTasks(ctx, task{"worker", worker}, task{"HTTP failed", broken})
	if err == nil || err.Error() != "HTTP failed" || ctx.Err() != nil {
		t.Fatal("unexpected task failure handling")
	}
	select {
	case <-stopped:
	default:
		t.Fatal("returned before the other worker stopped")
	}
}

func TestExecuteDoesNotEchoInvalidArguments(t *testing.T) {
	t.Setenv(databaseURLEnv, "")
	for _, args := range [][]string{{"DO-NOT-LOG"}, {"serve", "DO-NOT-LOG"}, {"serve", "--DO-NOT-LOG"}} {
		if err := execute(t.Context(), args); err == nil || err.Error() != invalidArgumentsMessage {
			t.Fatal("expected a safe command-line error")
		}
	}
	if err := execute(t.Context(), []string{"serve"}); err == nil || err.Error() != databaseURLRequiredMessage {
		t.Fatal("expected the missing database message")
	}
}
