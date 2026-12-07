package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/gateway"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/dazhongzong/agentflow/internal/platform/redis"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	gin.SetMode(gin.ReleaseMode)
	// Surface sanitized dependency errors through the application's logger.
	goredis.SetLogger(redisDiagnostics{logger: logger})
	if err := run(logger); err != nil {
		logger.Error("http server failed", "error", err)
		os.Exit(1)
	}
}

type redisDiagnostics struct {
	logger *slog.Logger
}

func (d redisDiagnostics) Printf(ctx context.Context, _ string, _ ...any) {
	d.logger.DebugContext(ctx, "redis driver diagnostic")
}

func run(logger *slog.Logger) (err error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	grants := make(map[string][]string)
	if value := strings.TrimSpace(os.Getenv("AF_MOCK_TENANTS")); value != "" {
		for _, tenant := range strings.Split(value, ",") {
			tenant = strings.ToLower(strings.TrimSpace(tenant))
			if !auth.ValidID(tenant) {
				return errors.New("AF_MOCK_TENANTS must contain comma-separated tenant UUIDs")
			}
			grants[tenant] = []string{model.MockID}
		}
	}
	models := model.NewRegistry(map[string]model.Binding{
		model.MockID: {Upstream: "mock-local", Provider: model.Mock{}},
	}, grants)

	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(signals, cfg.Database)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(database.SQL)) }()

	redisClient, err := redis.Open(signals, cfg.Redis)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, redisClient.Close()) }()

	listener, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}

	var ready atomic.Bool
	router := httpapi.NewRouter(logger, &ready,
		httpapi.Probe{Timeout: cfg.Database.PingTimeout, Pinger: database.SQL},
		httpapi.Probe{Timeout: cfg.Redis.PingTimeout, Pinger: redisClient},
	)
	authService := auth.NewService(auth.NewPostgresStore(database.GORM))
	httpapi.RegisterAuthRoutes(router, authService)
	httpapi.RegisterInferenceRoutes(router, authService, gateway.NewService(models, 30*time.Second))
	server := &http.Server{
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ready.Store(true)
	served := make(chan error, 1)
	go func() {
		served <- server.Serve(listener)
	}()
	logger.Info("http listening", "addr", listener.Addr().String())

	select {
	case err := <-served:
		ready.Store(false)
		return errors.Join(fmt.Errorf("serve HTTP: %w", err), server.Close())
	case <-signals.Done():
		ready.Store(false)
	}

	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		return errors.Join(fmt.Errorf("shut down HTTP: %w", err), server.Close())
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}
	return nil
}
