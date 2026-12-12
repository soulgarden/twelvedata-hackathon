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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/repository"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/worker"
	marketdata "github.com/soulgarden/twelvedata-hackathon/app/marketdata/repository"
)

const (
	engineCommandName   = "engine"
	serveCommandName    = "serve"
	serveCommandSummary = "Serve the alert engine HTTP API"

	apiKeyEnv       = "TWELVEDATA_API_KEY"
	restURLEnv      = "TWELVEDATA_REST_URL"
	wsURLEnv        = "TWELVEDATA_WS_URL"
	localTestKey    = "synthetic-local"
	localRESTPrefix = "http://127.0.0.1:"
	localWSPrefix   = "ws://127.0.0.1:"
	quotesPath      = "/v1/quotes/price"

	databaseURLEnv  = "DATABASE_URL"
	httpAddrEnv     = "HTTP_ADDR"
	defaultHTTPAddr = "127.0.0.1:18080"
	tcpNetwork      = "tcp"

	invalidArgumentsMessage             = "invalid command or arguments, see engine --help"
	invalidAPIKeyMessage                = apiKeyEnv + " must contain a single nonblank line when set"
	invalidMarketConfigMessage          = "invalid Twelve Data configuration, use both loopback endpoints with a local test key or neither"
	httpFailedMessage                   = "HTTP server failed"
	streamFailedMessage                 = "stream worker failed"
	dailyFailedMessage                  = "daily worker failed"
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

	return execute(ctx, os.Args[1:])
}

func execute(ctx context.Context, args []string) error {
	var serveErr error
	root := &cobra.Command{Use: engineCommandName, SilenceUsage: true, SilenceErrors: true}
	root.SetArgs(args)
	root.AddCommand(&cobra.Command{
		Use: serveCommandName, Short: serveCommandSummary, Args: cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) { serveErr = serve(cmd.Context()) },
	})
	// Cobra's parse errors can include the value of an unexpected argument.
	if err := root.ExecuteContext(ctx); err != nil {
		return errors.New(invalidArgumentsMessage)
	}
	return serveErr
}

type marketConfig struct {
	key, restURL, wsURL string
}

func loadMarketConfig() (marketConfig, error) {
	key, set := os.LookupEnv(apiKeyEnv)
	key = strings.TrimSpace(key)
	if set && (key == "" || strings.ContainsAny(key, "\r\n")) {
		return marketConfig{}, errors.New(invalidAPIKeyMessage)
	}
	config := marketConfig{
		key:     key,
		restURL: os.Getenv(restURLEnv),
		wsURL:   os.Getenv(wsURLEnv),
	}
	// Never mix test and production endpoints or send real credentials to a fake.
	if config.restURL == "" && config.wsURL == "" && config.key != localTestKey {
		return config, nil
	}
	if config.key != localTestKey || !localEndpoint(config.restURL, localRESTPrefix, "") ||
		!localEndpoint(config.wsURL, localWSPrefix, quotesPath) {
		return marketConfig{}, errors.New(invalidMarketConfigMessage)
	}
	return config, nil
}

func localEndpoint(raw, prefix, suffix string) bool {
	addr, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return false
	}
	port, ok := strings.CutSuffix(addr, suffix)
	if !ok {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n != 0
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

	config, err := loadMarketConfig()
	if err != nil {
		return err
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
		if ctx.Err() != nil {
			return nil
		}
		return errors.New(databaseInitializationFailedMessage)
	}
	cancel()

	gin.SetMode(gin.ReleaseMode)
	listener, err := net.Listen(tcpNetwork, addr)
	if err != nil {
		return errors.New(cannotListenMessage)
	}
	var svc *service.Service
	var tasks []task
	if config.key == "" {
		svc = service.New(repo)
	} else {
		source := marketdata.NewDaily(config.restURL, config.key, nil, repo)
		defer source.Close()
		svc = service.NewWithDaily(repo, source)
		tasks = append(tasks, task{dailyFailedMessage, svc.RunDaily})
	}
	// Even without a key the worker drains the committed inbox after a restart.
	var stream *worker.Stream
	if config.wsURL == "" {
		stream = worker.NewStream(repo, svc, config.key)
	} else {
		stream = worker.NewStreamAt(repo, svc, config.key, config.wsURL)
	}
	handler := controller.New(svc)
	tasks = append(tasks, task{streamFailedMessage, stream.Run}, task{httpFailedMessage, func(ctx context.Context) error {
		return runHTTP(ctx, listener, handler)
	}})
	return runTasks(ctx, tasks...)
}

type task struct {
	failure string
	run     func(context.Context) error
}

// All tasks are long-lived. Stop siblings on the first exit, then wait for
// all of them (including the stream's final flush) before closing the pool.
func runTasks(ctx context.Context, tasks ...task) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, len(tasks))
	for _, task := range tasks {
		go func() {
			err := task.run(ctx)
			if ctx.Err() != nil && (err == nil || errors.Is(err, ctx.Err())) {
				done <- nil
				return
			}
			// Never propagate provider or connection details to main.
			done <- errors.New(task.failure)
		}()
	}
	var failure error
	for range tasks {
		err := <-done
		cancel()
		failure = errors.Join(failure, err)
	}
	return failure
}

func runHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var connections sync.WaitGroup
	server := &http.Server{
		ConnState: func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				connections.Add(1)
			case http.StateClosed, http.StateHijacked:
				connections.Done()
			}
		},
		BaseContext: func(net.Listener) context.Context { return ctx },
		Handler:     handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 2 * time.Minute,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10,
	}
	slog.Info(engineListeningMessage, logAddressKey, listener.Addr().String())
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(listener)
		stop()
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := server.Shutdown(shutdown)
	if err != nil {
		_ = server.Close()
	}
	serveErr := <-done
	// Close may have interrupted a request still using the database. Once
	// Serve returns no new connection can join this group.
	connections.Wait()
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return err
}
