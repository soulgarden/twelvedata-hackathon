package cmd

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServeRejectsMissingAndInvalidDatabaseURL(t *testing.T) {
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
		done <- runHTTP(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			cancel() // Shutdown starts while the response is still in flight.
			w.WriteHeader(http.StatusNoContent)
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
