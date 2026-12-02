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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dazhongzong/agentflow/internal/config"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/dazhongzong/agentflow/internal/platform/db"
	"github.com/gin-gonic/gin"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	gin.SetMode(gin.ReleaseMode)
	if err := run(logger); err != nil {
		logger.Error("http server failed", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) (err error) {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(signals, cfg.Database)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close(database.SQL)) }()

	listener, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}

	var ready atomic.Bool
	server := &http.Server{
		Handler:           httpapi.NewRouter(logger, &ready, cfg.Database.PingTimeout, database.SQL),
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
