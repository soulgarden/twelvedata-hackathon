// Package cmd wires the engine's command-line entry points.
package cmd

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := &cobra.Command{Use: "engine", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(&cobra.Command{
		Use: "serve", Short: "Serve the alert engine HTTP API", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return serve(cmd.Context()) },
	})
	return root.ExecuteContext(ctx)
}

func serve(ctx context.Context) error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:18080"
	}

	setup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(setup, dsn)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer pool.Close()
	repo := repository.New(pool)
	if err := repo.Migrate(setup); err != nil {
		return errors.New("database initialization failed")
	}
	cancel()

	gin.SetMode(gin.ReleaseMode)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.New("cannot listen on HTTP_ADDR")
	}
	return runHTTP(ctx, listener, controller.New(service.New(repo)))
}

func runHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10,
	}
	slog.Info("engine listening", "address", listener.Addr().String())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
