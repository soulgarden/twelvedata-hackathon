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

const (
	engineCommandName   = "engine"
	serveCommandName    = "serve"
	serveCommandSummary = "Serve the alert engine HTTP API"

	databaseURLEnv  = "DATABASE_URL"
	httpAddrEnv     = "HTTP_ADDR"
	defaultHTTPAddr = "127.0.0.1:18080"
	tcpNetwork      = "tcp"

	databaseURLRequiredMessage          = databaseURLEnv + " is required"
	invalidDatabaseConfigMessage        = "invalid database configuration"
	databaseInitializationFailedMessage = "database initialization failed"
	cannotListenMessage                 = "cannot listen on " + httpAddrEnv
	engineListeningMessage              = "engine listening"
	logAddressKey                       = "address"
)

func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := &cobra.Command{Use: engineCommandName, SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(&cobra.Command{
		Use: serveCommandName, Short: serveCommandSummary, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return serve(cmd.Context()) },
	})
	return root.ExecuteContext(ctx)
}

func serve(ctx context.Context) error {
	dsn := os.Getenv(databaseURLEnv)
	if dsn == "" {
		return errors.New(databaseURLRequiredMessage)
	}
	addr := os.Getenv(httpAddrEnv)
	if addr == "" {
		addr = defaultHTTPAddr
	}

	setup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(setup, dsn)
	if err != nil {
		return errors.New(invalidDatabaseConfigMessage)
	}
	defer pool.Close()
	repo := repository.New(pool)
	if err := repo.Migrate(setup); err != nil {
		return errors.New(databaseInitializationFailedMessage)
	}
	cancel()

	gin.SetMode(gin.ReleaseMode)
	listener, err := net.Listen(tcpNetwork, addr)
	if err != nil {
		return errors.New(cannotListenMessage)
	}
	return runHTTP(ctx, listener, controller.New(service.New(repo)))
}

func runHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10,
	}
	slog.Info(engineListeningMessage, logAddressKey, listener.Addr().String())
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
